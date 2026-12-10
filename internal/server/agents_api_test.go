package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/mistergregg/unire/internal/agent"
	"github.com/mistergregg/unire/internal/egress"
	"github.com/mistergregg/unire/internal/runner"
	"github.com/mistergregg/unire/internal/terminal"
)

// RunOnce makes the fake runner answer sign-in status questions. Results come
// from box.status, keyed by the first word of the command.
func (r fakeRunner) RunOnce(_ context.Context, argv []string) (string, bool, error) {
	r.box.mu.Lock()
	defer r.box.mu.Unlock()
	r.box.statusAsked = append(r.box.statusAsked, argv[0])
	if res, ok := r.box.status[argv[0]]; ok {
		return res.out, res.ok, nil
	}
	return "", false, io.ErrUnexpectedEOF
}

type statusResult struct {
	out string
	ok  bool
}

var _ runner.OneShot = fakeRunner{}

func (b *fakeBox) setStatus(m map[string]statusResult) {
	b.mu.Lock()
	b.status = m
	b.mu.Unlock()
}

func (b *fakeBox) asked() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.statusAsked...)
}

func TestAgentsPageListsAgentsWithSignInStatus(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.box.setStatus(map[string]statusResult{
		"claude": {`{"loggedIn": true, "authMethod": "claude.ai"}`, true},
		"codex":  {"Not logged in", true},
		"sh":     {"", true}, // antigravity's sign-in file check
	})
	code, body := e.do("GET", "/api/agents", nil)
	if code != 200 {
		t.Fatalf("agents = %d %s", code, body)
	}
	var list []map[string]any
	json.Unmarshal([]byte(body), &list)
	got := map[string]map[string]any{}
	for _, a := range list {
		got[a["id"].(string)] = a
	}
	if len(got) < 3 {
		t.Fatalf("want claude, codex and antigravity: %s", body)
	}
	if got["claude"]["loggedIn"] != true || got["codex"]["loggedIn"] != false || got["antigravity"]["loggedIn"] != true {
		t.Errorf("sign-in states wrong: claude=%v codex=%v antigravity=%v", got["claude"]["loggedIn"], got["codex"]["loggedIn"], got["antigravity"]["loggedIn"])
	}
	for _, a := range list {
		if a["label"] == "" || a["description"] == "" || (a["endpoint"] != true && a["loginHelp"] == "") {
			t.Errorf("incomplete agent: %v", a)
		}
		if _, leaked := a["LoginArgv"]; leaked {
			t.Error("commands must not be sent to the browser")
		}
	}
	if v := got["codex"]["verified"].(map[string]any); v["unattended"] != false {
		t.Errorf("codex has not been run for real, so it must not claim to be: %v", v)
	}
}

func TestStatusUnknownIsNotReportedAsSignedOut(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.box.setStatus(map[string]statusResult{}) // every status question fails
	_, body := e.do("GET", "/api/agents", nil)
	var list []map[string]any
	json.Unmarshal([]byte(body), &list)
	for _, a := range list {
		if a["endpoint"] == true {
			continue
		}
		if a["loggedIn"] != nil {
			t.Errorf("%v: when the check itself fails the answer is unknown, not %v", a["id"], a["loggedIn"])
		}
		if a["statusNote"] == nil || a["statusNote"] == "" {
			t.Errorf("%v: unknown status should say why", a["id"])
		}
	}
}

func TestStatusIsCachedUntilRechecked(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.box.setStatus(map[string]statusResult{"claude": {`{"loggedIn": false}`, true}, "codex": {"Not logged in", true}, "sh": {"", false}})
	e.do("GET", "/api/agents", nil)
	first := len(e.box.asked())
	e.do("GET", "/api/agents", nil)
	if len(e.box.asked()) != first {
		t.Error("a second request inside the cache window should not start more containers")
	}
	e.box.setStatus(map[string]statusResult{"claude": {`{"loggedIn": true}`, true}, "codex": {"Not logged in", true}, "sh": {"", false}})
	_, body := e.do("POST", "/api/agents/recheck", nil)
	if !strings.Contains(strings.ReplaceAll(body, " ", ""), `"id":"claude"`) || !strings.Contains(body, `"loggedIn":true`) {
		t.Errorf("recheck should show the new state: %s", body)
	}
}

func TestLaunchRefusedWhenAVerifiedAgentIsSignedOut(t *testing.T) {
	e := newEnv(t)
	base := withServer(t, e, "tok")
	e.box.setStatus(map[string]statusResult{"claude": {`{"loggedIn": false}`, true}, "codex": {"Not logged in", true}, "sh": {"", false}})
	code, res := e.launch(base, nil) // claude
	if code != http.StatusBadRequest || !strings.Contains(res["error"].(string), "Claude Code is not signed in") || !strings.Contains(res["error"].(string), "Agents") {
		t.Errorf("want a clear refusal pointing at the Agents page, got %d %v", code, res)
	}
	if len(e.box.snapshot()) != 0 {
		t.Error("nothing may run for a signed-out agent")
	}
	// Codex's check is unverified (it is a guess), so it must not block a launch.
	code, res = e.launch(base, map[string]any{"agent": "codex"})
	if code != http.StatusCreated {
		t.Errorf("an unverified status check must never block: %d %v", code, res)
	}
	e.waitStatus(res["id"].(string), "done")
}

func TestLaunchAllowedWhenTheSignInCheckCannotRun(t *testing.T) {
	e := newEnv(t)
	base := withServer(t, e, "tok")
	e.box.setStatus(map[string]statusResult{}) // the check fails: unknown
	if code, res := e.launch(base, nil); code != http.StatusCreated {
		t.Errorf("an unknown status must not block: %d %v", code, res)
	} else {
		e.waitStatus(res["id"].(string), "done")
	}
}

func TestInspectAndResetRunTheAgentsOwnCommands(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.box.setStatus(map[string]statusResult{
		"sh":     {"Antigravity files (name, bytes):\n  auth.json  82", true},
		"claude": {`{"loggedIn": true}`, true},
		"codex":  {"Not logged in", true},
	})
	code, body := e.do("POST", "/api/agents/antigravity/inspect", nil)
	if code != 200 || !strings.Contains(body, "auth.json") || !strings.Contains(body, `"ok":true`) {
		t.Errorf("inspect = %d %s", code, body)
	}
	before := len(e.box.asked())
	if code, _ := e.do("POST", "/api/agents/antigravity/reset", nil); code != 200 {
		t.Fatalf("reset = %d", code)
	}
	if len(e.box.asked()) <= before || e.box.asked()[before] != "sh" {
		t.Errorf("reset should have run the agent's own reset command, asked: %v", e.box.asked())
	}
	if code, _ := e.do("POST", "/api/agents/nope/reset", nil); code != http.StatusNotFound {
		t.Errorf("unknown agent = %d", code)
	}
}

func TestResetForgetsTheCachedSignInState(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.box.setStatus(map[string]statusResult{"claude": {`{"loggedIn": true}`, true}, "codex": {"Not logged in", true}, "sh": {"done", true}})
	e.do("GET", "/api/agents", nil)
	e.box.setStatus(map[string]statusResult{"claude": {`{"loggedIn": false}`, true}, "codex": {"Not logged in", true}, "sh": {"done", true}})
	e.do("POST", "/api/agents/claude/reset", nil)
	_, body := e.do("GET", "/api/agents", nil)
	var list []map[string]any
	json.Unmarshal([]byte(body), &list)
	for _, a := range list {
		if a["id"] == "claude" && a["loggedIn"] != false {
			t.Errorf("after a reset the page must show the new state, got %v", a["loggedIn"])
		}
	}
}

func TestLastSignInOutputIsKeptCleanedAndOwnerOnly(t *testing.T) {
	e := newEnv(t)
	e.setup()
	started := withTerminal(e)
	if code, _ := e.do("GET", "/api/agents/antigravity/last-signin", nil); code != http.StatusNotFound {
		t.Errorf("before any sign-in = %d, want 404", code)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, e.wsURL("/api/agents/antigravity/login"), &websocket.DialOptions{HTTPHeader: e.cookieHeader()})
	if err != nil {
		t.Fatal(err)
	}
	// The terminal shows an error, a link and a code.
	deadline := time.Now().Add(3 * time.Second)
	for started.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if started.count() == 0 {
		t.Fatal("terminal process never started")
	}
	started.get(0).in <- []byte("\x1b[31mFailed to sign in. Message: needs GOOGLE_CLOUD_PROJECT\x1b[0m\r\nhttps://accounts.google.com/o/oauth2/v2/auth?state=SECRETSTATE\r\ncode 4/0AeanS0Zq2x9abcDEFghiJKL\r\n")
	if _, _, err := c.Read(ctx); err != nil { // wait until the browser has received it
		t.Fatal(err)
	}
	code, body := e.do("GET", "/api/agents/antigravity/last-signin", nil)
	if code != 200 || !strings.Contains(body, "Failed to sign in. Message: needs GOOGLE_CLOUD_PROJECT") {
		t.Fatalf("last sign-in = %d %s", code, body)
	}
	for _, secret := range []string{"SECRETSTATE", "4/0AeanS0Zq2x9abcDEFghiJKL", "\\u001b"} {
		if strings.Contains(body, secret) {
			t.Errorf("leaked %q: %s", secret, body)
		}
	}
	c.Close(websocket.StatusNormalClosure, "")
	e.do("POST", "/api/logout", nil)
	if code, _ := e.do("GET", "/api/agents/antigravity/last-signin", nil); code != http.StatusUnauthorized {
		t.Errorf("without login = %d", code)
	}
}

func TestAgentToolsAreOwnerOnlyAndPostOnly(t *testing.T) {
	e := newEnv(t)
	e.setup()
	if code, _ := e.do("GET", "/api/agents/antigravity/reset", nil); code == 200 {
		t.Error("a reset must not be reachable with GET (a link or image could trigger it)")
	}
	if code, _ := e.do("POST", "/api/agents/antigravity/reset", nil, true); code != http.StatusForbidden {
		t.Errorf("a reset without the CSRF header = %d, want 403", code)
	}
	e.do("POST", "/api/logout", nil)
	for _, p := range []string{"/api/agents/antigravity/reset", "/api/agents/antigravity/inspect"} {
		if code, _ := e.do("POST", p, nil); code != http.StatusUnauthorized {
			t.Errorf("%s without login = %d", p, code)
		}
	}
}

func TestInspectOutputIsCapped(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.box.setStatus(map[string]statusResult{"sh": {strings.Repeat("x", 50000), true}})
	_, body := e.do("POST", "/api/agents/antigravity/inspect", nil)
	if len(body) > 5000 {
		t.Errorf("output not capped: %d bytes", len(body))
	}
}

// ---- login terminal ----

type echoProc struct {
	mu     sync.Mutex
	in     chan []byte
	closed chan struct{}
	once   sync.Once
	sizes  [][2]uint16
	argv   []string
}

func newEchoProc(argv []string) *echoProc {
	return &echoProc{in: make(chan []byte, 16), closed: make(chan struct{}), argv: argv}
}
func (p *echoProc) Read(b []byte) (int, error) {
	select {
	case d := <-p.in:
		return copy(b, d), nil
	case <-p.closed:
		return 0, io.EOF
	}
}
func (p *echoProc) Write(b []byte) (int, error) {
	p.in <- append([]byte(nil), b...)
	return len(b), nil
}
func (p *echoProc) Resize(c, r uint16) error {
	p.mu.Lock()
	p.sizes = append(p.sizes, [2]uint16{c, r})
	p.mu.Unlock()
	return nil
}
func (p *echoProc) Wait() error  { <-p.closed; return nil }
func (p *echoProc) Close() error { p.once.Do(func() { close(p.closed) }); return nil }
func (p *echoProc) isClosed() bool {
	select {
	case <-p.closed:
		return true
	default:
		return false
	}
}

// startedProcs are the echoProcs the server started, safe to read while it starts more.
type startedProcs struct {
	mu   sync.Mutex
	list []*echoProc
}

func (s *startedProcs) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.list)
}

func (s *startedProcs) get(i int) *echoProc {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.list[i]
}

// withTerminal makes the server start echoProcs instead of Docker containers.
func withTerminal(e *env) *startedProcs {
	started := &startedProcs{}
	e.srv.terminalFor = func(Sandbox) terminal.Starter {
		return func(argv []string, cols, rows uint16) (terminal.Process, error) {
			p := newEchoProc(argv)
			p.sizes = append(p.sizes, [2]uint16{cols, rows})
			started.mu.Lock()
			started.list = append(started.list, p)
			started.mu.Unlock()
			return p, nil
		}
	}
	return started
}

func (e *env) wsURL(path string) string { return "ws" + strings.TrimPrefix(e.ts.URL, "http") + path }

func (e *env) cookieHeader() http.Header {
	u, _ := url.Parse(e.ts.URL)
	h := http.Header{}
	for _, c := range e.c.Jar.Cookies(u) {
		h.Add("Cookie", c.Name+"="+c.Value)
	}
	return h
}

func TestLoginTerminalCarriesKeystrokesAndRunsOnlyTheFixedCommand(t *testing.T) {
	e := newEnv(t)
	e.setup()
	started := withTerminal(e)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	c, _, err := websocket.Dial(ctx, e.wsURL("/api/agents/codex/login?cols=120&rows=40"), &websocket.DialOptions{HTTPHeader: e.cookieHeader()})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Write(ctx, websocket.MessageBinary, []byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	_, data, err := c.Read(ctx)
	if err != nil || string(data) != "hello\n" {
		t.Fatalf("echo = %q, %v", data, err)
	}
	if err := c.Write(ctx, websocket.MessageText, []byte(`{"type":"resize","cols":150,"rows":50}`)); err != nil {
		t.Fatal(err)
	}
	// A resize with a silly size is ignored.
	_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"resize","cols":60000,"rows":1}`))
	time.Sleep(150 * time.Millisecond)

	p := started.get(0)
	want, _ := agent.Get("codex")
	if strings.Join(p.argv, " ") != strings.Join(want.Info().LoginArgv, " ") {
		t.Errorf("ran %v, want the agent's own sign-in command %v", p.argv, want.Info().LoginArgv)
	}
	p.mu.Lock()
	sizes := append([][2]uint16(nil), p.sizes...)
	p.mu.Unlock()
	if len(sizes) != 2 || sizes[0] != [2]uint16{120, 40} || sizes[1] != [2]uint16{150, 50} {
		t.Errorf("sizes = %v, want start 120x40 then 150x50 and no bogus size", sizes)
	}

	// Closing the browser connection ends the command.
	c.Close(websocket.StatusNormalClosure, "bye")
	deadline := time.Now().Add(3 * time.Second)
	for !p.isClosed() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !p.isClosed() {
		t.Error("the command must be stopped when the terminal closes")
	}
}

func TestLoginTerminalRefusals(t *testing.T) {
	e := newEnv(t)
	e.setup()
	withTerminal(e)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dial := func(path string, h http.Header) (*http.Response, error) {
		_, resp, err := websocket.Dial(ctx, e.wsURL(path), &websocket.DialOptions{HTTPHeader: h})
		return resp, err
	}

	if resp, _ := dial("/api/agents/claude/login", nil); resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("without login: %v", resp)
	}
	if resp, _ := dial("/api/agents/nope/login", e.cookieHeader()); resp == nil || resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown agent: %v", resp)
	}
	// A page on another site cannot drive the owner's terminal.
	foreign := e.cookieHeader()
	foreign.Set("Origin", "https://evil.example")
	if resp, err := dial("/api/agents/claude/login", foreign); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Errorf("a foreign Origin must be refused with 403, got %v err=%v", resp, err)
	}
	// The browser cannot pick the command: there is no parameter for one.
	c, _, err := websocket.Dial(ctx, e.wsURL("/api/agents/claude/login?cmd=sh&argv=sh"), &websocket.DialOptions{HTTPHeader: e.cookieHeader()})
	if err != nil {
		t.Fatal(err)
	}
	c.Close(websocket.StatusNormalClosure, "")
}

func TestOnlyOneLoginTerminalAtATime(t *testing.T) {
	e := newEnv(t)
	e.setup()
	withTerminal(e)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	first, _, err := websocket.Dial(ctx, e.wsURL("/api/agents/claude/login"), &websocket.DialOptions{HTTPHeader: e.cookieHeader()})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	_, resp, err := websocket.Dial(ctx, e.wsURL("/api/agents/codex/login"), &websocket.DialOptions{HTTPHeader: e.cookieHeader()})
	if err == nil || resp == nil || resp.StatusCode != http.StatusConflict {
		t.Errorf("a second terminal should be refused with 409, got %v err=%v", resp, err)
	}
	first.Close(websocket.StatusNormalClosure, "")
	// After the first closes, a new one can open.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if c, _, err := websocket.Dial(ctx, e.wsURL("/api/agents/codex/login"), &websocket.DialOptions{HTTPHeader: e.cookieHeader()}); err == nil {
			c.Close(websocket.StatusNormalClosure, "")
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Error("a new terminal should open after the first one closed")
}

func TestClosingTheTerminalForgetsCachedSignInState(t *testing.T) {
	e := newEnv(t)
	e.setup()
	withTerminal(e)
	e.box.setStatus(map[string]statusResult{"claude": {`{"loggedIn": false}`, true}, "codex": {"Not logged in", true}, "sh": {"", false}})
	e.do("GET", "/api/agents", nil)
	e.box.setStatus(map[string]statusResult{"claude": {`{"loggedIn": true}`, true}, "codex": {"Not logged in", true}, "sh": {"", false}})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, e.wsURL("/api/agents/claude/login"), &websocket.DialOptions{HTTPHeader: e.cookieHeader()})
	if err != nil {
		t.Fatal(err)
	}
	c.Close(websocket.StatusNormalClosure, "")
	time.Sleep(300 * time.Millisecond)
	_, body := e.do("GET", "/api/agents", nil)
	var list []map[string]any
	json.Unmarshal([]byte(body), &list)
	for _, a := range list {
		if a["id"] == "claude" && a["loggedIn"] != true {
			t.Errorf("after the sign-in terminal closed, the page should show the new state: %v", a["loggedIn"])
		}
	}
}

type blockingStatusRunner struct {
	fakeRunner
	gate  chan struct{}
	calls *int
	mu    *sync.Mutex
}

func (r blockingStatusRunner) RunOnce(ctx context.Context, argv []string) (string, bool, error) {
	if argv[0] == "claude" && r.gate != nil {
		r.mu.Lock()
		*r.calls++
		r.mu.Unlock()
		select {
		case <-r.gate:
		case <-ctx.Done():
			return "", false, ctx.Err()
		}
	}
	return r.fakeRunner.RunOnce(ctx, argv)
}

func TestExpiredStatusRefreshesInBackgroundAndCoalesces(t *testing.T) {
	e := newEnv(t)
	e.setup()
	var nowUnix atomic.Int64
	nowUnix.Store(1794870000)
	e.srv.now = func() time.Time { return time.Unix(nowUnix.Load(), 0) }

	e.box.setStatus(map[string]statusResult{
		"claude": {`{"loggedIn": false}`, true},
		"codex":  {"Not logged in", true},
		"sh":     {"", false},
	})
	code, _ := e.do("GET", "/api/agents", nil)
	if code != 200 {
		t.Fatalf("initial agents = %d", code)
	}

	// Expire the cache and make the next claude check block on gate.
	nowUnix.Add(int64((statusTTL + time.Minute) / time.Second))
	e.box.setStatus(map[string]statusResult{
		"claude": {`{"loggedIn": true}`, true},
		"codex":  {"Not logged in", true},
		"sh":     {"", false},
	})
	gate := make(chan struct{})
	var mu sync.Mutex
	calls := 0
	e.srv.runnerFactory = func(Sandbox) runner.Runner {
		return blockingStatusRunner{fakeRunner: fakeRunner{box: e.box}, gate: gate, calls: &calls, mu: &mu}
	}

	// Two concurrent GET /api/agents calls must return immediately with cached status
	// and coalesce onto a single background refresh.
	done := make(chan int, 2)
	start := time.Now()
	for range 2 {
		go func() {
			resp, err := e.c.Get(e.ts.URL + "/api/agents")
			if err != nil {
				done <- 0
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			done <- resp.StatusCode
		}()
	}
	for range 2 {
		if c := <-done; c != 200 {
			t.Fatalf("stale GET /api/agents = %d", c)
		}
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("stale GET /api/agents blocked for %v; want immediate return", elapsed)
	}

	// Release the background check and verify the updated status appears once done.
	close(gate)
	e.srv.signins.wg.Wait()

	mu.Lock()
	gotCalls := calls
	mu.Unlock()
	if gotCalls != 1 {
		t.Errorf("concurrent background refresh ran %d times; want 1", gotCalls)
	}

	_, body := e.do("GET", "/api/agents", nil)
	var list []map[string]any
	json.Unmarshal([]byte(body), &list)
	for _, a := range list {
		if a["id"] == "claude" && a["loggedIn"] != true {
			t.Errorf("after background refresh, claude loggedIn = %v, want true", a["loggedIn"])
		}
	}
}

func TestOllamaEndpointConfigModelsAndLaunch(t *testing.T) {
	var mu sync.Mutex
	var authSeen []string
	modelsJSON := `{"models":[{"name":"qwen2.5-coder:32b"},{"name":"llama3.3:70b"}]}`
	ollamaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		authSeen = append(authSeen, r.Header.Get("Authorization"))
		body := modelsJSON
		mu.Unlock()
		_, _ = w.Write([]byte(body))
	}))
	defer ollamaSrv.Close()

	e := newEnv(t)
	e.setup()

	// Unconfigured Ollama cannot start a session and cannot open a login terminal.
	if code, body := e.do("POST", "/api/sessions", map[string]any{"agent": "ollama", "prompt": "hi"}); code != 400 || !strings.Contains(body, "not configured") {
		t.Fatalf("unconfigured start = %d %s", code, body)
	}
	if code, _ := e.do("POST", "/api/agents/ollama/inspect", nil); code != 400 {
		t.Fatalf("ollama inspect = %d; want 400", code)
	}
	if code, _ := e.do("PUT", "/api/agents/claude/endpoint", map[string]any{"url": ollamaSrv.URL}); code != 400 {
		t.Fatalf("claude endpoint = %d; want 400", code)
	}

	// Bad URL or invalid contextWindow is rejected cleanly.
	if code, _ := e.do("PUT", "/api/agents/ollama/endpoint", map[string]any{"url": "not-a-url"}); code != 400 {
		t.Fatalf("bad URL = %d; want 400", code)
	}
	if code, _ := e.do("PUT", "/api/agents/ollama/endpoint", map[string]any{"url": ollamaSrv.URL, "contextWindow": 64}); code != 400 {
		t.Fatalf("too small contextWindow = %d; want 400", code)
	}
	if code, _ := e.do("PUT", "/api/agents/ollama/endpoint", map[string]any{"url": ollamaSrv.URL, "contextWindow": -1}); code != 400 {
		t.Fatalf("negative contextWindow = %d; want 400", code)
	}

	// Save Ollama URL without API key: probes /api/tags and saves models.
	code, body := e.do("PUT", "/api/agents/ollama/endpoint", map[string]any{"url": ollamaSrv.URL + "/v1", "contextWindow": 65536})
	if code != 200 {
		t.Fatalf("PUT endpoint = %d %s", code, body)
	}
	var res struct {
		EndpointURL   string   `json:"endpointUrl"`
		HasAPIKey     bool     `json:"hasApiKey"`
		ContextWindow int      `json:"contextWindow"`
		Models        []string `json:"models"`
	}
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatal(err)
	}
	if res.EndpointURL != ollamaSrv.URL || res.HasAPIKey || res.ContextWindow != 65536 || !slices.Equal(res.Models, []string{"qwen2.5-coder:32b", "llama3.3:70b"}) {
		t.Fatalf("unexpected endpoint response: %+v", res)
	}
	mu.Lock()
	if len(authSeen) != 1 || authSeen[0] != "" {
		t.Errorf("expected no auth header without API key, got %v", authSeen)
	}
	mu.Unlock()

	// Save an API key, then update URL without re-sending key or contextWindow: both are preserved.
	code, body = e.do("PUT", "/api/agents/ollama/endpoint", map[string]any{"url": ollamaSrv.URL, "apiKey": "tok-abc"})
	if code != 200 || !strings.Contains(body, `"hasApiKey":true`) || !strings.Contains(body, `"contextWindow":65536`) {
		t.Fatalf("PUT with apiKey = %d %s", code, body)
	}
	code, body = e.do("PUT", "/api/agents/ollama/endpoint", map[string]any{"url": ollamaSrv.URL + "/"})
	if code != 200 || !strings.Contains(body, `"hasApiKey":true`) || !strings.Contains(body, `"contextWindow":65536`) {
		t.Fatalf("PUT keeping apiKey = %d %s", code, body)
	}
	mu.Lock()
	if len(authSeen) < 3 || authSeen[1] != "Bearer tok-abc" || authSeen[2] != "Bearer tok-abc" {
		t.Errorf("expected Bearer tok-abc preserved, got %v", authSeen)
	}
	mu.Unlock()

	// Refreshing models hits /api/tags over HTTP and updates the agent's model list.
	mu.Lock()
	modelsJSON = `{"models":[{"name":"deepseek-r1:14b"}]}`
	mu.Unlock()
	if code, _ := e.do("POST", "/api/agents/models/refresh", nil); code != 200 {
		t.Fatalf("refresh = %d", code)
	}
	e.srv.models.wg.Wait()
	_, agentsBody := e.do("GET", "/api/agents", nil)
	var list []map[string]any
	_ = json.Unmarshal([]byte(agentsBody), &list)
	var ollamaView map[string]any
	for _, a := range list {
		if a["id"] == "ollama" {
			ollamaView = a
		}
	}
	if ollamaView == nil || ollamaView["loggedIn"] != true || ollamaView["endpointUrl"] != ollamaSrv.URL || ollamaView["contextWindow"] != float64(65536) {
		t.Fatalf("unexpected ollama view: %v", ollamaView)
	}
	if gotModels, _ := ollamaView["models"].([]any); len(gotModels) != 1 || gotModels[0] != "deepseek-r1:14b" {
		t.Fatalf("ollama models after refresh = %v", ollamaView["models"])
	}

	// Launching an Ollama session succeeds once configured.
	if code, sbody := e.do("POST", "/api/sessions", map[string]any{"agent": "ollama", "model": "deepseek-r1:14b", "prompt": "hi", "network": "full"}); code != 201 {
		t.Fatalf("POST /api/sessions = %d %s", code, sbody)
	}
	e.srv.sessions.Wait()

	// With no network chosen, an Ollama chat starts in agent-only mode while the
	// saved default (internet) still applies to other agents; /api/network says so.
	code, sbody := e.do("POST", "/api/sessions", map[string]any{"agent": "ollama", "model": "deepseek-r1:14b", "prompt": "hi"})
	if code != 201 || !strings.Contains(sbody, `"network":"agent-only"`) {
		t.Fatalf("ollama default network = %d %s", code, sbody)
	}
	e.srv.sessions.Wait()
	if got := e.srv.defaultNetworkFor("claude"); got != egress.ModeInternet {
		t.Errorf("claude default network = %q; want internet", got)
	}
	if _, nbody := e.do("GET", "/api/network", nil); !strings.Contains(nbody, `"agentModes":{"ollama":"agent-only"}`) {
		t.Errorf("/api/network agentModes missing: %s", nbody)
	}

	// Clear contextWindow explicitly, clear API key, then delete endpoint altogether.
	code, body = e.do("PUT", "/api/agents/ollama/endpoint", map[string]any{"url": ollamaSrv.URL, "contextWindow": 0})
	if code != 200 || !strings.Contains(body, `"contextWindow":0`) {
		t.Fatalf("clear contextWindow = %d %s", code, body)
	}
	if ep := e.srv.agentEndpoint("ollama"); ep.ContextWindow != 0 {
		t.Fatalf("agentEndpoint.ContextWindow = %d; want 0", ep.ContextWindow)
	}
	code, body = e.do("PUT", "/api/agents/ollama/endpoint", map[string]any{"url": ollamaSrv.URL, "clearKey": true, "contextWindow": 32768})
	if code != 200 || !strings.Contains(body, `"hasApiKey":false`) || !strings.Contains(body, `"contextWindow":32768`) {
		t.Fatalf("clearKey = %d %s", code, body)
	}
	if code, body := e.do("DELETE", "/api/agents/ollama/endpoint", nil); code != 200 || !strings.Contains(body, `"endpointUrl":""`) || !strings.Contains(body, `"contextWindow":0`) {
		t.Fatalf("DELETE endpoint = %d %s", code, body)
	}
	if ep := e.srv.agentEndpoint("ollama"); ep.ContextWindow != 0 {
		t.Fatalf("agentEndpoint.ContextWindow after DELETE = %d; want 0", ep.ContextWindow)
	}
	if code, _ := e.do("POST", "/api/sessions", map[string]any{"agent": "ollama", "prompt": "hi"}); code != 400 {
		t.Fatalf("start after DELETE = %d; want 400", code)
	}
}
