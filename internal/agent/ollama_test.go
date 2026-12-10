package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestNormalizeOllamaURLAndHostPort(t *testing.T) {
	cases := []struct {
		in       string
		wantBase string
		wantV1   string
		wantHost string
	}{
		{"http://192.168.1.50:11434", "http://192.168.1.50:11434", "http://192.168.1.50:11434/v1", "192.168.1.50:11434"},
		{"http://192.168.1.50:11434/", "http://192.168.1.50:11434", "http://192.168.1.50:11434/v1", "192.168.1.50:11434"},
		{"http://192.168.1.50:11434/v1", "http://192.168.1.50:11434", "http://192.168.1.50:11434/v1", "192.168.1.50:11434"},
		{"https://ollama.example.com/proxy/", "https://ollama.example.com/proxy", "https://ollama.example.com/proxy/v1", "ollama.example.com:443"},
		{"http://[fd00::2]:11434/v1/", "http://[fd00::2]:11434", "http://[fd00::2]:11434/v1", "[fd00::2]:11434"},
	}
	for _, c := range cases {
		base, v1, err := NormalizeOllamaURL(c.in)
		if err != nil || base != c.wantBase || v1 != c.wantV1 {
			t.Errorf("NormalizeOllamaURL(%q) = (%q, %q, %v); want (%q, %q, nil)", c.in, base, v1, err, c.wantBase, c.wantV1)
		}
		hp, err := OllamaHostPort(c.in)
		if err != nil || hp != c.wantHost {
			t.Errorf("OllamaHostPort(%q) = (%q, %v); want (%q, nil)", c.in, hp, err, c.wantHost)
		}
	}

	bad := []string{
		"",
		"   ",
		"ftp://ollama.local:11434",
		"192.168.1.50:11434",
		"http://user:pass@192.168.1.50:11434",
		"http://192.168.1.50:11434?x=1",
		"http://192.168.1.50:11434#frag",
		`http://192.168.1.50:11434/"bad`,
		"http://192.168.1.50:11434\nfoo",
		"http://",
	}
	for _, in := range bad {
		if _, _, err := NormalizeOllamaURL(in); err == nil {
			t.Errorf("NormalizeOllamaURL(%q) = nil; want error", in)
		}
	}
}

func TestFetchAndParseOllamaModels(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" {
			http.NotFound(w, r)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"models":[{"name":"qwen2.5-coder:32b"},{"name":"llama3.3:70b"},{"name":"qwen2.5-coder:32b"},{"name":"bad model with spaces"}]}`))
	}))
	defer srv.Close()

	models, err := FetchOllamaModels(context.Background(), srv.Client(), EndpointConfig{URL: srv.URL + "/v1", APIKey: "tok-1"})
	if err != nil {
		t.Fatalf("FetchOllamaModels: %v", err)
	}
	if gotAuth != "Bearer tok-1" {
		t.Errorf("Authorization = %q; want Bearer tok-1", gotAuth)
	}
	if !slices.Equal(models, []string{"qwen2.5-coder:32b", "llama3.3:70b"}) {
		t.Errorf("models = %v", models)
	}

	// Without API key, no Authorization header is sent.
	gotAuth = "unexpected"
	if _, err := FetchOllamaModels(context.Background(), srv.Client(), EndpointConfig{URL: srv.URL}); err != nil {
		t.Fatalf("FetchOllamaModels without key: %v", err)
	}
	if gotAuth != "" {
		t.Errorf("Authorization without key = %q; want empty", gotAuth)
	}
}

func TestOllamaCommandsAndLive(t *testing.T) {
	base, err := Get("ollama")
	if err != nil {
		t.Fatalf("Get(ollama): %v", err)
	}
	if !base.Info().Endpoint || len(base.Info().Models) != 0 {
		t.Fatalf("ollama Info should be endpoint-configured with no hardcoded models: %+v", base.Info())
	}
	if _, err := base.Command("hi", HandsOff, ""); err == nil {
		t.Error("unconfigured ollama Command should fail")
	}
	if _, _, err := base.(Live).StartLive(LiveOptions{Prompt: "hi", Mode: HandsOff}); err == nil {
		t.Error("unconfigured ollama StartLive should fail")
	}

	ea := base.(EndpointAdapter)
	// Without API key: no env_key and no ExecEnv.
	noKey := ea.WithEndpoint(EndpointConfig{URL: "http://192.168.1.50:11434"}).WithModel("qwen2.5-coder:32b")
	if env := noKey.(EndpointAdapter).ExecEnv(); len(env) != 0 {
		t.Errorf("ExecEnv without key = %v; want empty", env)
	}
	argv, err := noKey.Command("--help me", HandsOff, "")
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	wantCfg := []string{
		"-c", `model_provider="unire_ollama"`,
		"-c", `model_providers.unire_ollama.name="Ollama"`,
		"-c", `model_providers.unire_ollama.base_url="http://192.168.1.50:11434/v1"`,
		"-c", `model_providers.unire_ollama.wire_api="responses"`,
		"-c", "analytics.enabled=false",
	}
	for _, f := range []string{"apps", "incremental_tools", "incremental_tools_legacy", "incremental_tools_legacy_gcp", "deferred_tool_world_state", "plugins", "remote_plugin", "tool_suggest"} {
		wantCfg = append(wantCfg, "-c", "features."+f+"=false")
	}
	want := append(append([]string{"codex", "exec", "--dangerously-bypass-approvals-and-sandbox", "--skip-git-repo-check"}, wantCfg...), "--model", "qwen2.5-coder:32b", "--", "--help me")
	if !reflect.DeepEqual(argv, want) {
		t.Errorf("Command = %v\nwant:      %v", argv, want)
	}

	// With API key: adds env_key and ExecEnv, never puts secret on argv.
	withKey := ea.WithEndpoint(EndpointConfig{URL: "http://192.168.1.50:11434", APIKey: "secret-k"}).WithModel("qwen2.5-coder:32b")
	if env := withKey.(EndpointAdapter).ExecEnv(); env["UNIRE_OLLAMA_KEY"] != "secret-k" {
		t.Errorf("ExecEnv = %v", env)
	}
	liveArgv, drv, err := withKey.(Live).StartLive(LiveOptions{Prompt: "hi", Mode: HandsOff, Dir: "/workspace"})
	if err != nil {
		t.Fatalf("StartLive: %v", err)
	}
	if drv == nil {
		t.Fatal("StartLive returned nil driver")
	}
	if joined := strings.Join(liveArgv, " "); strings.Contains(joined, "secret-k") || !strings.Contains(joined, `env_key="UNIRE_OLLAMA_KEY"`) {
		t.Errorf("liveArgv unexpected: %v", liveArgv)
	}

	// With ContextWindow: passes model_context_window and 85% auto-compact limit.
	withCtx := ea.WithEndpoint(EndpointConfig{URL: "http://192.168.1.50:11434", ContextWindow: 65536}).WithModel("qwen2.5-coder:32b")
	ctxArgv, err := withCtx.Command("hi", HandsOff, "")
	if err != nil {
		t.Fatalf("Command with ContextWindow: %v", err)
	}
	if joined := strings.Join(ctxArgv, " "); !strings.Contains(joined, "-c model_context_window=65536 -c model_auto_compact_token_limit=55705") {
		t.Errorf("Command with ContextWindow missing flags: %v", ctxArgv)
	}
	ctxLiveArgv, _, err := withCtx.(Live).StartLive(LiveOptions{Prompt: "hi", Mode: HandsOff, Dir: "/workspace"})
	if err != nil {
		t.Fatalf("StartLive with ContextWindow: %v", err)
	}
	if joined := strings.Join(ctxLiveArgv, " "); !strings.Contains(joined, "-c model_context_window=65536 -c model_auto_compact_token_limit=55705") {
		t.Errorf("StartLive with ContextWindow missing flags: %v", ctxLiveArgv)
	}
	for _, bad := range []int{-1, 64, MinOllamaContextWindow - 1, MaxOllamaContextWindow + 1} {
		if err := ValidateOllamaContextWindow(bad); err == nil {
			t.Errorf("ValidateOllamaContextWindow(%d) = nil; want error", bad)
		}
		if _, err := ea.WithEndpoint(EndpointConfig{URL: "http://192.168.1.50:11434", ContextWindow: bad}).Command("hi", HandsOff, ""); err == nil {
			t.Errorf("Command with invalid ContextWindow(%d) succeeded; want error", bad)
		}
	}

	if _, ok := noKey.FollowUp("hi", HandsOff, "ref"); ok {
		t.Error("FollowUp should return false")
	}
	if noKey.MemoryMode() != MemoryPrompt {
		t.Errorf("MemoryMode = %v; want MemoryPrompt", noKey.MemoryMode())
	}
}

func TestExplainCodexErrorOllamaAccount(t *testing.T) {
	raw := "stream disconnected before completion: This model requires an Ollama account. Please sign in to Ollama to use this model."
	got := explainCodexError(raw)
	if !strings.Contains(got, "ollama signin") || !strings.Contains(got, raw) {
		t.Fatalf("hint missing or original text lost: %q", got)
	}
	for _, other := range []string{"", "connection refused", "context length exceeded"} {
		if explainCodexError(other) != other {
			t.Fatalf("unrelated error %q was changed", other)
		}
	}
}
