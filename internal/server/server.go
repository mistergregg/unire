// Package server is the Unire controller: the owner's login, the vault, git
// server settings and the web UI. No API response ever contains a secret.
//
// Unire has exactly one account, the owner's. There is no way to add users:
// agent logins and tokens belong to one person, and a second person runs
// their own instance.
package server

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/mistergregg/unire/addons"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/mistergregg/unire/internal/egress"
	"github.com/mistergregg/unire/internal/errlog"
	"github.com/mistergregg/unire/internal/gitprovider"
	"github.com/mistergregg/unire/internal/pulls"
	"github.com/mistergregg/unire/internal/runner"
	"github.com/mistergregg/unire/internal/safe"
	"github.com/mistergregg/unire/internal/sessions"
	"github.com/mistergregg/unire/internal/store"
	"github.com/mistergregg/unire/internal/vault"
)

//go:embed web
var webFS embed.FS

const (
	cookieName   = "unire_session"
	minPassword  = 10
	maxFailures  = 5
	lockoutTime  = time.Minute
	adminHashKey = "admin_hash"
)

// Server holds the controller's state.
type Server struct {
	dataDir string
	store   *store.Store
	vault   *vault.Vault

	// viewerKey is in the address of add-on viewer files (see viewers_api.go).
	viewerKey string

	sessions      *sessions.Manager
	pulls         *pulls.Service
	keep          keepTries // pull requests being brought up to date with their base
	catalog       catalogCache
	stopCleanup   chan struct{}
	stopOnce      sync.Once
	probe         healthProbe // how the health page asks Docker about the host
	cleanup       lastCleanup
	runnerFactory RunnerFactory
	egressProxy   *egress.Proxy
	egressInfo    egress.Info
	terminalFor   TerminalFactory
	termBusy      atomic.Bool // one sign-in terminal at a time
	signins       statusCache
	transcripts   transcripts
	previews      *previewService

	mu       sync.Mutex
	failures map[string]failure
	proxies  []*net.IPNet // UNIRE_TRUSTED_PROXIES: peers whose X-Forwarded-For is believed
	now      func() time.Time
	usage    usageProbes
	models   modelsProbes
	bgCtx    context.Context
	bgCancel context.CancelFunc
	bgWG     sync.WaitGroup

	addonBuilds addonBuilder  // add-on images built on this host (addons_build.go)
	addonSvc    addonServices // containers of add-ons that run services (addon_services.go)
	sources     sourceCache   // what was read from each add-on source (addon_sources.go)
	httpClient  *http.Client  // optional override for outbound HTTP calls (tests)
	// addonDefault is the add-on source every install has (addon_sources.go);
	// empty in tests unless a test sets it.
	addonDefault addonDefault

	// privSeen is when a private chat was last opened, so one nobody is looking
	// at can be removed. The page also removes it the moment the owner leaves.
	privMu   sync.Mutex
	privSeen map[string]time.Time
}

type failure struct {
	count int
	until time.Time
}

// New opens the data directory (creating the database and key on first run)
// and runs sessions in Docker.
func New(dataDir string) (*Server, error) {
	// Containers from a previous run (a crash, a kill, an update) belong to
	// sessions that no longer exist.
	cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	if n, err := runner.CleanupOrphans(cctx); n > 0 {
		fmt.Fprintf(os.Stderr, "removed %d container(s) left behind by an earlier run\n", n)
	} else if err != nil {
		fmt.Fprintf(os.Stderr, "could not check for leftover containers (is Docker reachable?): %v\n", err)
	}
	cancel()
	proxy := egress.NewProxy()
	s, err := NewWithEgress(dataDir, dockerRunner, proxy, egress.Setup(context.Background(), proxy))
	if err == nil {
		// The default add-on source is always there; download it if it is not here yet.
		s.addonDefault = addonDefault{Repo: defaultAddonRepo}
		s.bgWG.Add(1)
		safe.Go("default add-on source", func() {
			defer s.bgWG.Done()
			s.ensureDefaultSource(s.bgCtx)
		})
		// Fetch a newer sandbox image now, so the first session or sign-in after
		// an update does not wait for the download, then refresh model lists
		// from the current CLIs.
		s.bgWG.Add(1)
		safe.Go("image and models refresh", func() {
			defer s.bgWG.Done()
			runner.Refresh(s.bgCtx, s.sandbox().Image)
			if s.bgCtx.Err() != nil {
				return
			}
			s.warmAgentStatuses()
			s.refreshAllModels(true)
		})
	}
	return s, err
}

// NewWith is New with a custom way to build sandboxes and no network
// protection (used by tests).
func NewWith(dataDir string, rf RunnerFactory) (*Server, error) {
	return NewWithEgress(dataDir, rf, egress.NewProxy(), egress.Info{Reason: "not configured"})
}

// NewWithEgress is NewWith with network protection supplied by the caller.
func NewWithEgress(dataDir string, rf RunnerFactory, proxy *egress.Proxy, info egress.Info) (*Server, error) {
	st, err := store.Open(dataDir)
	if err != nil {
		return nil, err
	}
	v, err := vault.Open(st.DB(), dataDir)
	if err != nil {
		st.Close()
		return nil, err
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	s := &Server{viewerKey: newViewerKey(), dataDir: dataDir, store: st, vault: v, runnerFactory: rf, egressProxy: proxy, egressInfo: info,
		terminalFor: dockerTerminal, signins: statusCache{m: map[string]statusEntry{}}, failures: map[string]failure{}, proxies: parseTrustedProxies(os.Getenv("UNIRE_TRUSTED_PROXIES")), now: time.Now,
		bgCtx: bgCtx, bgCancel: bgCancel,
		usage:  usageProbes{last: map[string]time.Time{}, busy: map[string]bool{}, note: map[string]string{}},
		models: modelsProbes{last: map[string]time.Time{}, busy: map[string]bool{}, dirty: map[string]bool{}, gen: map[string]uint64{}, note: map[string]string{}}}
	proxy.SetGateway(addons.GatewayHost, s.gatewayHandler())
	s.pulls = &pulls.Service{Store: st, Provider: s.provider}
	s.previews = newPreviewService()
	s.stopCleanup = make(chan struct{})
	s.probe = dockerProbe{}
	s.connectErrorLog()
	safe.Go("automatic fix", func() { s.runAutoFix(s.stopCleanup) })
	safe.Go("automations", func() { s.runAutomations(s.stopCleanup) })
	safe.Go("cleanup", func() { s.runCleanup(s.stopCleanup) })
	// A private chat is not kept. Collect what it left on disk, then drop the
	// rows (sessions.New does that) and the files.
	privRoots, privIDs, err := privateLeftovers(st)
	if err != nil {
		st.Close()
		return nil, err
	}
	s.sessions, err = sessions.New(st, s.sessionConfig)
	if err != nil {
		for _, id := range privIDs {
			sessions.RemoveAttachments(filepath.Join(dataDir, "attachments"), id)
		}
		st.Close()
		return nil, err
	}
	s.dropPrivateFiles(privRoots, privIDs)
	safe.Go("private chats", func() { s.runPrivateSweep(s.stopCleanup) })
	s.startAddonServices()
	return s, nil
}

// Close stops running sessions and releases the database.
func (s *Server) Close() error {
	s.stopOnce.Do(func() {
		if s.bgCancel != nil {
			s.bgCancel()
		}
		close(s.stopCleanup)
	})
	s.sessions.Shutdown()
	errlog.SetSink(nil)
	s.previews.shutdown()
	s.usage.wg.Wait()
	s.models.wg.Wait()
	s.signins.wg.Wait()
	s.bgWG.Wait()
	return s.store.Close()
}

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("POST /api/setup", s.setup)
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/logout", s.logout)

	mux.HandleFunc("GET /api/logins", s.auth(s.listLogins))
	mux.HandleFunc("DELETE /api/logins/{id}", s.auth(s.revokeLogin))
	mux.HandleFunc("POST /api/logins/revoke-all", s.auth(s.revokeAll))
	mux.HandleFunc("POST /api/password", s.auth(s.changePassword))
	mux.HandleFunc("GET /api/backup", s.auth(s.backup))

	mux.HandleFunc("GET /api/agents", s.auth(s.listAgents))
	mux.HandleFunc("GET /api/usage", s.auth(s.getUsage))
	mux.HandleFunc("POST /api/agents/recheck", s.auth(s.recheckAgents))
	mux.HandleFunc("POST /api/agents/models/refresh", s.auth(s.refreshModelsEndpoint))
	mux.HandleFunc("PUT /api/agents/{id}/model", s.auth(s.putAgentModel))
	mux.HandleFunc("PUT /api/agents/{id}/endpoint", s.auth(s.putAgentEndpoint))
	mux.HandleFunc("DELETE /api/agents/{id}/endpoint", s.auth(s.deleteAgentEndpoint))
	mux.HandleFunc("GET /api/agents/{id}/last-signin", s.auth(s.lastSignin))
	mux.HandleFunc("POST /api/agents/{id}/inspect", s.auth(s.agentTool(false)))
	mux.HandleFunc("POST /api/agents/{id}/reset", s.auth(s.agentTool(true)))
	mux.HandleFunc("GET /api/agents/{id}/login", s.auth(s.loginTerminal))
	mux.HandleFunc("GET /api/sandbox", s.auth(s.getSandbox))
	mux.HandleFunc("PUT /api/sandbox", s.auth(s.putSandbox))
	mux.HandleFunc("GET /api/addons", s.auth(s.getAddons))
	mux.HandleFunc("PUT /api/addons", s.auth(s.putAddons))
	mux.HandleFunc("PUT /api/addons/{id}/settings", s.auth(s.putAddonSettings))
	mux.HandleFunc("POST /api/addons/sources", s.auth(s.addAddonSource))
	mux.HandleFunc("POST /api/addons/sources/update", s.auth(s.updateAddonSource))
	mux.HandleFunc("POST /api/addons/sources/remove", s.auth(s.removeAddonSource))
	mux.HandleFunc("POST /api/addons/cleanup", s.auth(s.cleanupAddons))
	mux.HandleFunc("GET /api/memory", s.auth(s.listMemory))
	mux.HandleFunc("GET /api/memory/repo", s.auth(s.getRepoMemory))
	mux.HandleFunc("PUT /api/memory/repo", s.auth(s.putRepoMemory))
	mux.HandleFunc("POST /api/memory/repo/restore", s.auth(s.restoreRepoMemory))
	mux.HandleFunc("DELETE /api/memory/repo", s.auth(s.deleteRepoMemory))
	mux.HandleFunc("GET /api/memory/search", s.auth(s.searchMemory))
	mux.HandleFunc("GET /api/memory/summaries/{id}", s.auth(s.getSummary))
	mux.HandleFunc("DELETE /api/memory/summaries/{id}", s.auth(s.deleteSummary))
	mux.HandleFunc("GET /api/network", s.auth(s.getNetwork))
	mux.HandleFunc("PUT /api/network", s.auth(s.putNetwork))
	mux.HandleFunc("POST /api/network/allow", s.auth(s.allowAddress))
	mux.HandleFunc("GET /api/workspaces", s.auth(s.listWorkspaces))
	mux.HandleFunc("POST /api/workspaces", s.auth(s.saveWorkspace))
	mux.HandleFunc("DELETE /api/workspaces/{id}", s.auth(s.deleteWorkspace))
	mux.HandleFunc("POST /api/repos/suggest", s.auth(s.suggestRepos))
	mux.HandleFunc("GET /api/memory/stats", s.auth(s.memoryStats))
	mux.HandleFunc("GET /api/health", s.auth(s.getHealth))
	mux.HandleFunc("GET /api/errors", s.auth(s.listErrors))
	mux.HandleFunc("POST /api/errors/{id}/status", s.auth(s.setErrorStatus))
	mux.HandleFunc("DELETE /api/errors/{id}", s.auth(s.deleteError))
	mux.HandleFunc("POST /api/client-errors", s.auth(s.clientError))
	mux.HandleFunc("GET /api/pulls/settings", s.auth(s.getPullSettings))
	mux.HandleFunc("GET /api/tasks", s.auth(s.listTasks))
	mux.HandleFunc("GET /api/tasks/{id}", s.auth(s.getTask))
	mux.HandleFunc("POST /api/tasks", s.auth(s.createTask))
	mux.HandleFunc("PATCH /api/tasks/{id}", s.auth(s.updateTask))
	mux.HandleFunc("PUT /api/pulls/settings", s.auth(s.putPullSettings))
	mux.HandleFunc("GET /api/limits", s.auth(s.getLimits))
	mux.HandleFunc("PUT /api/limits", s.auth(s.putLimits))
	mux.HandleFunc("GET /api/appearance", s.auth(s.getAppearance))
	mux.HandleFunc("PUT /api/appearance", s.auth(s.putAppearance))
	mux.HandleFunc("GET /api/automations", s.auth(s.listAutomations))
	mux.HandleFunc("POST /api/automations", s.auth(s.createAutomation))
	mux.HandleFunc("PUT /api/automations/{id}", s.auth(s.updateAutomation))
	mux.HandleFunc("DELETE /api/automations/{id}", s.auth(s.deleteAutomation))
	mux.HandleFunc("POST /api/automations/{id}/enabled", s.auth(s.setAutomationEnabled))
	mux.HandleFunc("POST /api/automations/{id}/run", s.auth(s.runAutomationNow))
	mux.HandleFunc("GET /api/sessions", s.auth(s.listSessions))
	mux.HandleFunc("POST /api/sessions", s.auth(s.startSession))
	mux.HandleFunc("POST /api/sessions/viewed", s.auth(s.markViewed))
	mux.HandleFunc("GET /api/sessions/{id}", s.auth(s.getSession))
	mux.HandleFunc("GET /api/sessions/{id}/logs", s.auth(s.sessionLogs))
	mux.HandleFunc("GET /api/sessions/{id}/thread", s.auth(s.getThread))
	mux.HandleFunc("POST /api/sessions/{id}/reply", s.auth(s.replyToSession))
	mux.HandleFunc("GET /api/sessions/{id}/fork", s.auth(s.getFork))
	mux.HandleFunc("GET /api/sessions/{id}/links", s.auth(s.getLinks))
	mux.HandleFunc("POST /api/sessions/{id}/parent", s.auth(s.setParent))
	mux.HandleFunc("GET /api/pulls", s.auth(s.listAllPulls))
	mux.HandleFunc("GET /api/sessions/{id}/pulls", s.auth(s.getPulls))
	mux.HandleFunc("POST /api/sessions/{id}/pulls", s.auth(s.openPull))
	mux.HandleFunc("POST /api/sessions/{id}/pulls/dismiss", s.auth(s.dismissPullProposal))
	mux.HandleFunc("POST /api/sessions/{id}/pulls/state", s.auth(s.setPullOpen))
	mux.HandleFunc("POST /api/sessions/{id}/pulls/update", s.auth(s.updatePull))
	mux.HandleFunc("POST /api/sessions/{id}/autofix", s.auth(s.setAutoFix))
	mux.HandleFunc("POST /api/sessions/{id}/autofix/retry", s.auth(s.retryAutoFix))
	mux.HandleFunc("GET /api/sessions/{id}/pulls/failure", s.auth(s.getPullFailure))
	mux.HandleFunc("POST /api/sessions/{id}/answer", s.auth(s.answerQuestion))
	mux.HandleFunc("GET /api/sessions/{id}/attachments/{file}", s.auth(s.getAttachment))
	mux.HandleFunc("POST /api/uploads", s.auth(s.upload))
	mux.HandleFunc("DELETE /api/uploads/{id}", s.auth(s.deleteUpload))
	mux.HandleFunc("POST /api/sessions/{id}/steer", s.auth(s.steerSession))
	mux.HandleFunc("POST /api/sessions/{id}/steer/{msg}/now", s.auth(s.promoteSteer))
	mux.HandleFunc("GET /api/sessions/{id}/previews", s.auth(s.listPreviews))
	mux.HandleFunc("POST /api/sessions/{id}/previews/{repo}/{name}/start", s.auth(s.startPreview))
	mux.HandleFunc("POST /api/sessions/{id}/previews/{repo}/{name}/stop", s.auth(s.stopPreview))
	mux.HandleFunc("GET /api/sessions/{id}/previews/{repo}/{name}", s.auth(s.getPreview))
	mux.HandleFunc("GET /api/sessions/{id}/previews/{repo}/{name}/logs", s.auth(s.previewLogs))
	mux.HandleFunc("POST /api/sessions/{id}/stop", s.auth(s.stopSession))
	mux.HandleFunc("DELETE /api/sessions/{id}", s.auth(s.deleteSession))
	mux.HandleFunc("POST /api/sessions/{id}/discard", s.auth(s.discardSession))

	mux.HandleFunc("GET /api/viewers", s.auth(s.listViewers))
	mux.HandleFunc("GET /addon-viewers/{key}/{addon}/{file...}", s.viewerFile)
	mux.HandleFunc("GET /api/types", s.auth(s.types))
	mux.HandleFunc("GET /api/servers", s.auth(s.listServers))
	mux.HandleFunc("POST /api/servers", s.auth(s.addServer))
	mux.HandleFunc("POST /api/servers/{id}/test", s.auth(s.testServer))
	mux.HandleFunc("POST /api/servers/{id}/test-pulls", s.auth(s.testPullRequestAccess))
	mux.HandleFunc("POST /api/servers/{id}/audit-repos", s.auth(s.auditReposHTTP))
	mux.HandleFunc("PUT /api/servers/{id}/token", s.auth(s.replaceToken))
	mux.HandleFunc("DELETE /api/servers/{id}", s.auth(s.deleteServer))
	mux.HandleFunc("GET /api/servers/{id}/repos", s.auth(s.listRepos))

	sub, _ := fs.Sub(webFS, "web")
	mux.Handle("/", http.FileServer(http.FS(sub)))
	return s.securityHeaders(s.csrf(s.recordErrors(mux)))
}

func previewFrameSource(r *http.Request) string {
	host := requestHost(r)
	if host == "" {
		return ""
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == ':') {
			return ""
		}
	}
	if strings.Contains(host, ":") {
		return "http://[" + host + "]:*"
	}
	return "http://" + host + ":*"
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		csp := "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'"
		// Add-on viewers are frames of this server (viewers_api.go), previews of their own ports.
		frames := "'self'"
		if s.previews != nil && s.previews.hub != nil {
			if src := previewFrameSource(r); src != "" {
				frames += " " + src
			}
		}
		csp += "; frame-src " + frames
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// csrf rejects state-changing requests that lack our custom header. A
// cross-site form or fetch cannot set it without a CORS preflight we never
// answer; the session cookie is also SameSite=Strict.
func (s *Server) csrf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				writeErr(w, http.StatusForbidden, "cross-site request rejected")
				return
			}
			if r.Header.Get("X-Requested-With") != "unire" {
				writeErr(w, http.StatusForbidden, "missing X-Requested-With header")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// ---- logins ----

func (s *Server) currentLogin(r *http.Request) (id string, token string, ok bool) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return "", "", false
	}
	id, ok, err = s.store.CheckLogin(c.Value)
	if err != nil || !ok {
		return "", "", false
	}
	return id, c.Value, true
}

func (s *Server) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, _, ok := s.currentLogin(r); !ok {
			writeErr(w, http.StatusUnauthorized, "not logged in")
			return
		}
		h(w, r)
	}
}

func setCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
		MaxAge: int(store.LoginTTL.Seconds()),
	})
}

func clearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1})
}

func (s *Server) startLogin(w http.ResponseWriter, r *http.Request) error {
	tok, err := s.store.CreateLogin(r.UserAgent(), s.clientIP(r))
	if err != nil {
		return err
	}
	setCookie(w, r, tok)
	return nil
}

// parseTrustedProxies reads a comma-separated list of addresses and CIDR
// ranges. Entries that do not parse are ignored.
func parseTrustedProxies(list string) []*net.IPNet {
	var out []*net.IPNet
	for _, e := range strings.Split(list, ",") {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		if !strings.Contains(e, "/") {
			if ip := net.ParseIP(e); ip != nil {
				if ip.To4() != nil {
					e += "/32"
				} else {
					e += "/128"
				}
			}
		}
		if _, n, err := net.ParseCIDR(e); err == nil {
			out = append(out, n)
		}
	}
	return out
}

func (s *Server) trusted(ip net.IP) bool {
	for _, n := range s.proxies {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// clientIP is the address of whoever is calling. Behind a reverse proxy the
// connection comes from the proxy, so when that peer is listed in
// UNIRE_TRUSTED_PROXIES the address comes from X-Forwarded-For instead: the
// right-most entry that is not itself a trusted proxy. With no list set, the
// header is ignored, since anyone could forge it.
func (s *Server) clientIP(r *http.Request) string {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		peer = r.RemoteAddr
	}
	if len(s.proxies) == 0 {
		return peer
	}
	if pip := net.ParseIP(peer); pip == nil || !s.trusted(pip) {
		return peer
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		h := strings.TrimSpace(hops[i])
		ip := net.ParseIP(h)
		if ip == nil {
			break // not an address: stop trusting the rest of the chain
		}
		if !s.trusted(ip) {
			return ip.String()
		}
	}
	return peer
}

// pruneFailures drops lockout records that no longer matter. s.mu is held.
func (s *Server) pruneFailures() {
	if len(s.failures) < 256 {
		return
	}
	now := time.Now()
	for ip, f := range s.failures {
		if f.until.IsZero() || now.After(f.until) {
			delete(s.failures, ip)
		}
	}
}

// checkPassword verifies the owner's password with a per-IP lockout.
func (s *Server) checkPassword(r *http.Request, pw string) (ok, lockedOut bool) {
	ip := s.clientIP(r)
	s.mu.Lock()
	s.pruneFailures()
	f := s.failures[ip]
	if time.Now().Before(f.until) {
		s.mu.Unlock()
		return false, true
	}
	s.mu.Unlock()

	hash, set, err := s.store.Setting(adminHashKey)
	ok = err == nil && set && bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil

	s.mu.Lock()
	defer s.mu.Unlock()
	if ok {
		delete(s.failures, ip)
		return true, false
	}
	f.count++
	if f.count >= maxFailures {
		f = failure{until: time.Now().Add(lockoutTime)}
	}
	s.failures[ip] = f
	return false, false
}

// ---- JSON helpers ----

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

func serverError(w http.ResponseWriter) {
	writeErr(w, http.StatusInternalServerError, "something went wrong saving that")
}

// ---- auth endpoints ----

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	_, set, _ := s.store.Setting(adminHashKey)
	_, tok, in := s.currentLogin(r)
	if in {
		setCookie(w, r, tok) // keeps the cookie's lifetime sliding with the login
	}
	writeJSON(w, http.StatusOK, map[string]bool{"setupDone": set, "loggedIn": in})
}

func hashPassword(pw string) (string, error) {
	if len(pw) < minPassword {
		return "", errors.New("password must be at least 10 characters")
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return "", errors.New("password is too long")
	}
	return string(h), nil
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	var req struct{ Password string }
	if !readJSON(w, r, &req) {
		return
	}
	h, err := hashPassword(req.Password)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// Atomic: only the first caller can ever set the owner's password.
	first, err := s.store.SetSettingIfUnset(adminHashKey, h)
	if err != nil {
		serverError(w)
		return
	}
	if !first {
		writeErr(w, http.StatusConflict, "already set up")
		return
	}
	if err := s.startLogin(w, r); err != nil {
		serverError(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req struct{ Password string }
	if !readJSON(w, r, &req) {
		return
	}
	ok, locked := s.checkPassword(r, req.Password)
	switch {
	case locked:
		writeErr(w, http.StatusTooManyRequests, "too many attempts, wait a minute")
	case !ok:
		writeErr(w, http.StatusUnauthorized, "wrong password")
	default:
		if err := s.startLogin(w, r); err != nil {
			serverError(w)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if id, _, ok := s.currentLogin(r); ok {
		_, _ = s.store.RevokeLogin(id)
	}
	clearCookie(w)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type loginView struct {
	ID        string `json:"id"`
	UserAgent string `json:"userAgent"`
	IP        string `json:"ip"`
	CreatedAt int64  `json:"createdAt"`
	LastSeen  int64  `json:"lastSeen"`
	Current   bool   `json:"current"`
}

func (s *Server) listLogins(w http.ResponseWriter, r *http.Request) {
	cur, _, _ := s.currentLogin(r)
	logins, err := s.store.Logins()
	if err != nil {
		serverError(w)
		return
	}
	out := []loginView{}
	for _, l := range logins {
		out = append(out, loginView{l.ID, l.UserAgent, l.IP, l.CreatedAt.Unix(), l.LastSeen.Unix(), l.ID == cur})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) revokeLogin(w http.ResponseWriter, r *http.Request) {
	cur, _, _ := s.currentLogin(r)
	id := r.PathValue("id")
	ok, err := s.store.RevokeLogin(id)
	switch {
	case err != nil:
		serverError(w)
	case !ok:
		writeErr(w, http.StatusNotFound, "no such login")
	default:
		if id == cur {
			clearCookie(w)
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

func (s *Server) revokeAll(w http.ResponseWriter, _ *http.Request) {
	if err := s.store.RevokeAllLogins(""); err != nil {
		serverError(w)
		return
	}
	clearCookie(w)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	var req struct{ Current, New string }
	if !readJSON(w, r, &req) {
		return
	}
	ok, locked := s.checkPassword(r, req.Current)
	if locked {
		writeErr(w, http.StatusTooManyRequests, "too many attempts, wait a minute")
		return
	}
	if !ok {
		writeErr(w, http.StatusUnauthorized, "current password is wrong")
		return
	}
	h, err := hashPassword(req.New)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.SetSetting(adminHashKey, h); err != nil {
		serverError(w)
		return
	}
	// A new password ends every other login, in case one of them was not yours.
	cur, _, _ := s.currentLogin(r)
	if err := s.store.RevokeAllLogins(cur); err != nil {
		serverError(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// backup streams a zip with a consistent copy of the database, any saved
// attachments, and, when the master key is stored in a file, the key. The
// key is what decrypts the vault, so the download is as sensitive as the
// vault itself.
func (s *Server) backup(w http.ResponseWriter, _ *http.Request) {
	rb := make([]byte, 6)
	_, _ = rand.Read(rb)
	tmp := filepath.Join(s.dataDir, "backup-"+hex.EncodeToString(rb)+".tmp")
	defer os.Remove(tmp)
	if err := s.store.Snapshot(tmp); err != nil {
		serverError(w)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="unire-backup-`+time.Now().Format("2006-01-02")+`.zip"`)
	zw := zip.NewWriter(w)
	defer zw.Close()
	add := func(name, path string) {
		f, err := os.Open(path)
		if err != nil {
			return
		}
		defer f.Close()
		if fw, err := zw.Create(name); err == nil {
			_, _ = io.Copy(fw, f)
		}
	}
	add(store.DBFileName, tmp)
	if vault.KeyInFile() {
		add(vault.KeyFileName, filepath.Join(s.dataDir, vault.KeyFileName))
	}
	_ = filepath.WalkDir(s.attachmentsDir(), func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && p == s.uploadsDir() {
			return filepath.SkipDir // files not (yet) attached to anything
		}
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(s.attachmentsDir(), p)
		if err != nil {
			return nil
		}
		add("attachments/"+filepath.ToSlash(rel), p)
		return nil
	})
}

// ---- git servers ----

type serverView struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Type               string `json:"type"`
	BaseURL            string `json:"baseUrl"`
	InsecureSkipVerify bool   `json:"insecureSkipVerify"`
	TokenSet           bool   `json:"tokenSet"` // never the token itself
}

func (s *Server) view(g store.GitServer) serverView {
	return serverView{g.ID, g.Name, g.Type, g.BaseURL, g.InsecureSkipVerify, s.vault.Has(g.TokenSecret)}
}

func (s *Server) types(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, gitprovider.Infos())
}

func (s *Server) listServers(w http.ResponseWriter, _ *http.Request) {
	list, err := s.store.GitServers()
	if err != nil {
		serverError(w)
		return
	}
	out := []serverView{}
	for _, g := range list {
		out = append(out, s.view(g))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) provider(g store.GitServer) (gitprovider.Provider, error) {
	tok, err := s.vault.Get(g.TokenSecret)
	if err != nil {
		return nil, errors.New("no token saved for this server")
	}
	return gitprovider.New(gitprovider.Config{
		Type: g.Type, BaseURL: g.BaseURL, Token: tok, InsecureSkipVerify: g.InsecureSkipVerify,
	})
}

func testWith(ctx context.Context, p gitprovider.Provider) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	return p.TestConnection(ctx)
}

func validBaseURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func (s *Server) addServer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name, Type, BaseURL, Token string
		InsecureSkipVerify         bool
	}
	if !readJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.BaseURL = strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	switch {
	case req.Name == "" || len(req.Name) > 60:
		writeErr(w, http.StatusBadRequest, "name is required (60 characters max)")
		return
	case req.Token == "":
		writeErr(w, http.StatusBadRequest, "token is required")
		return
	case req.BaseURL != "" && !validBaseURL(req.BaseURL):
		writeErr(w, http.StatusBadRequest, "base URL must start with http:// or https://")
		return
	}
	cfg := gitprovider.Config{Type: req.Type, BaseURL: req.BaseURL, Token: req.Token, InsecureSkipVerify: req.InsecureSkipVerify}
	p, err := gitprovider.New(cfg)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	user, err := testWith(r.Context(), p)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "connection test failed: "+err.Error())
		return
	}
	g, err := s.store.AddGitServer(store.GitServer{Name: req.Name, Type: req.Type, BaseURL: req.BaseURL, InsecureSkipVerify: req.InsecureSkipVerify})
	if err != nil {
		serverError(w)
		return
	}
	if err := s.vault.Set(g.TokenSecret, req.Token); err != nil {
		_, _, _ = s.store.RemoveGitServer(g.ID)
		serverError(w)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"server": s.view(g), "user": user})
}

func (s *Server) lookup(w http.ResponseWriter, r *http.Request) (store.GitServer, bool) {
	g, ok, err := s.store.GitServer(r.PathValue("id"))
	if err != nil {
		serverError(w)
		return g, false
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "no such server")
	}
	return g, ok
}

func (s *Server) testServer(w http.ResponseWriter, r *http.Request) {
	g, ok := s.lookup(w, r)
	if !ok {
		return
	}
	p, err := s.provider(g)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	user, err := testWith(r.Context(), p)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"user": user})
}

func (s *Server) replaceToken(w http.ResponseWriter, r *http.Request) {
	g, ok := s.lookup(w, r)
	if !ok {
		return
	}
	var req struct{ Token string }
	if !readJSON(w, r, &req) {
		return
	}
	if req.Token == "" {
		writeErr(w, http.StatusBadRequest, "token is required")
		return
	}
	p, err := gitprovider.New(gitprovider.Config{Type: g.Type, BaseURL: g.BaseURL, Token: req.Token, InsecureSkipVerify: g.InsecureSkipVerify})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	user, err := testWith(r.Context(), p)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "connection test failed: "+err.Error())
		return
	}
	if err := s.vault.Set(g.TokenSecret, req.Token); err != nil {
		serverError(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"user": user})
}

func (s *Server) deleteServer(w http.ResponseWriter, r *http.Request) {
	g, removed, err := s.store.RemoveGitServer(r.PathValue("id"))
	if err != nil {
		serverError(w)
		return
	}
	if !removed {
		writeErr(w, http.StatusNotFound, "no such server")
		return
	}
	_ = s.vault.Delete(g.TokenSecret)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) listRepos(w http.ResponseWriter, r *http.Request) {
	g, ok := s.lookup(w, r)
	if !ok {
		return
	}
	p, err := s.provider(g)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	repos, err := p.ListRepos(ctx, r.URL.Query().Get("q"))
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if repos == nil {
		repos = []gitprovider.Repo{}
	}
	writeJSON(w, http.StatusOK, repos)
}

func (s *Server) timeNow() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}
