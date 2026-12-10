package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ollama runs local or self-hosted Ollama models through the Codex CLI.
// Unlike cloud agents, it needs no account sign-in: the owner provides the
// Ollama server URL (and an optional API key if behind an auth proxy).
type ollama struct {
	Model         string
	URL           string
	APIKey        string
	ContextWindow int
}

func init() { Register(ollama{}) }

func (ollama) Name() string           { return "ollama" }
func (ollama) MemoryFile() string     { return "AGENTS.md" }
func (ollama) MemoryMode() MemoryMode { return MemoryPrompt }

func (o ollama) WithModel(model string) Adapter {
	o.Model = model
	return o
}

func (o ollama) WithEndpoint(cfg EndpointConfig) Adapter {
	o.URL = cfg.URL
	o.APIKey = cfg.APIKey
	o.ContextWindow = cfg.ContextWindow
	return o
}

func (o ollama) ExecEnv() map[string]string {
	if o.APIKey == "" {
		return nil
	}
	return map[string]string{"UNIRE_OLLAMA_KEY": o.APIKey}
}

func (ollama) Info() Info {
	return Info{
		ID:          "ollama",
		Label:       "Ollama",
		Description: "Your own Ollama server (runs via Codex; no OpenAI sign-in needed).",
		Endpoint:    true,
		Verified:    Verified{},
	}
}

// Hosts returns nil because the owner's configured Ollama server is allowed
// dynamically per session in sessions/network.go.
func (ollama) Hosts() []string { return nil }

// NormalizeOllamaURL validates raw and returns the base server URL (without
// trailing slash or /v1) and the OpenAI-compatible /v1 endpoint URL.
func NormalizeOllamaURL(raw string) (base string, apiV1 string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", errors.New("ollama URL is required")
	}
	for _, r := range raw {
		if r <= 0x20 || r == 0x7f || r == '"' || r == '\\' {
			return "", "", errors.New("ollama URL contains invalid characters")
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", fmt.Errorf("invalid ollama URL: %v", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", "", errors.New("ollama URL must start with http:// or https://")
	}
	if u.User != nil {
		return "", "", errors.New("ollama URL must not include a username or password; put any key in the API key field")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", "", errors.New("ollama URL must not include a query string or fragment")
	}
	host := u.Hostname()
	if host == "" {
		return "", "", errors.New("ollama URL must include a host name or IP address")
	}
	if p := u.Port(); p != "" {
		n, perr := strconv.Atoi(p)
		if perr != nil || n < 1 || n > 65535 {
			return "", "", errors.New("ollama URL has an invalid port")
		}
	}
	path := strings.TrimRight(u.Path, "/")
	path = strings.TrimSuffix(path, "/v1")
	u.Scheme = scheme
	u.Path = path
	u.RawPath = ""
	base = strings.TrimRight(u.String(), "/")
	return base, base + "/v1", nil
}

// OllamaHostPort returns host:port for raw so egress policies can allow the
// configured Ollama server even when it runs on a private LAN IP.
func OllamaHostPort(raw string) (string, error) {
	base, _, err := NormalizeOllamaURL(raw)
	if err != nil {
		return "", err
	}
	u, _ := url.Parse(base)
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return net.JoinHostPort(u.Hostname(), port), nil
}

// ErrNoOllamaModels is returned when Ollama answered 200 OK to /api/tags with
// no valid models installed yet.
var ErrNoOllamaModels = errors.New("ollama reported no models")

// ParseOllamaTags extracts valid model names from Ollama's GET /api/tags JSON.
func ParseOllamaTags(data []byte) ([]string, error) {
	var resp struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"models"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, errors.New("ollama returned an unexpected response")
	}
	var models []string
	seen := map[string]bool{}
	for _, entry := range resp.Models {
		id := entry.Name
		if id == "" {
			id = entry.Model
		}
		models = appendValidModel(models, seen, id)
	}
	if len(models) == 0 {
		return nil, ErrNoOllamaModels
	}
	return models, nil
}

// FetchOllamaModels queries <url>/api/tags (with optional Bearer auth) and
// returns the valid model names loaded on the server.
func FetchOllamaModels(ctx context.Context, client *http.Client, cfg EndpointConfig) ([]string, error) {
	base, _, err := NormalizeOllamaURL(cfg.URL)
	if err != nil {
		return nil, err
	}
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/tags", nil)
	if err != nil {
		return nil, err
	}
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach Ollama: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("could not read Ollama response: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(body))
		if msg != "" {
			return nil, fmt.Errorf("ollama returned HTTP %d: %s", resp.StatusCode, clip(msg, 120))
		}
		return nil, fmt.Errorf("ollama returned HTTP %d", resp.StatusCode)
	}
	return ParseOllamaTags(body)
}

// ollamaOffFeatures are Codex features that can add "additional_tools" input
// items or reach chatgpt.com, which Ollama's API cannot take.
var ollamaOffFeatures = []string{
	"apps",
	"incremental_tools",
	"incremental_tools_legacy",
	"incremental_tools_legacy_gcp",
	"deferred_tool_world_state",
	"plugins",
	"remote_plugin",
	"tool_suggest",
}

const (
	// MinOllamaContextWindow is the smallest non-zero context window allowed.
	// It rejects likely typos (such as "64" for 65536) and leaves room for
	// Codex's system prompt and auto-compaction threshold.
	MinOllamaContextWindow = 1024
	// MaxOllamaContextWindow bounds the token count to avoid overflow.
	MaxOllamaContextWindow = 16777216
)

// ValidateOllamaContextWindow checks n (0 means unset / default).
func ValidateOllamaContextWindow(n int) error {
	if n == 0 {
		return nil
	}
	if n < MinOllamaContextWindow {
		return fmt.Errorf("context window must be at least %d tokens (or leave blank for default)", MinOllamaContextWindow)
	}
	if n > MaxOllamaContextWindow {
		return fmt.Errorf("context window must be at most %d tokens", MaxOllamaContextWindow)
	}
	return nil
}

func (o ollama) configArgs() ([]string, error) {
	if strings.TrimSpace(o.URL) == "" {
		return nil, errors.New("ollama is not configured; open the Agents page and add its server URL first")
	}
	if err := ValidateOllamaContextWindow(o.ContextWindow); err != nil {
		return nil, err
	}
	_, apiV1, err := NormalizeOllamaURL(o.URL)
	if err != nil {
		return nil, err
	}
	args := []string{
		"-c", `model_provider="unire_ollama"`,
		"-c", `model_providers.unire_ollama.name="Ollama"`,
		"-c", `model_providers.unire_ollama.base_url="` + apiV1 + `"`,
		"-c", `model_providers.unire_ollama.wire_api="responses"`,
		// Codex adds extra tool definitions as "additional_tools" input items
		// (from its ChatGPT apps/connectors and deferred tools). Ollama's
		// Responses API rejects that item type, so keep every source of them
		// off; they need an OpenAI sign-in anyway.
	}
	// Codex otherwise sends usage metrics (token counts, model name, timings
	// and an install id) to ab.chatgpt.com. An Ollama chat is meant to stay on
	// the owner's own machines, so turn that off.
	args = append(args, "-c", "analytics.enabled=false")
	for _, f := range ollamaOffFeatures {
		args = append(args, "-c", "features."+f+"=false")
	}
	if o.APIKey != "" {
		args = append(args, "-c", `model_providers.unire_ollama.env_key="UNIRE_OLLAMA_KEY"`)
	}
	if o.ContextWindow > 0 {
		// Tell Codex the server's context window and compact at 85% so a single
		// large tool response does not push the next request past Ollama's cap.
		compactAt := o.ContextWindow * 85 / 100
		args = append(args,
			"-c", fmt.Sprintf("model_context_window=%d", o.ContextWindow),
			"-c", fmt.Sprintf("model_auto_compact_token_limit=%d", compactAt),
		)
	}
	return args, nil
}

func (o ollama) Command(prompt, mode, ref string) ([]string, error) {
	cfgArgs, err := o.configArgs()
	if err != nil {
		return nil, err
	}
	var model []string
	if o.Model != "" {
		model = []string{"--model", o.Model}
	}
	switch mode {
	case HandsOff:
		if prompt == "" {
			argv := append([]string{"codex", "--dangerously-bypass-approvals-and-sandbox"}, cfgArgs...)
			return append(argv, model...), nil
		}
		argv := append([]string{"codex", "exec", "--dangerously-bypass-approvals-and-sandbox", "--skip-git-repo-check"}, cfgArgs...)
		argv = append(argv, model...)
		return append(argv, "--", prompt), nil
	case AskFirst:
		argv := append([]string{"codex"}, cfgArgs...)
		argv = append(argv, model...)
		if prompt == "" {
			return argv, nil
		}
		return append(argv, "--", prompt), nil
	}
	return nil, fmt.Errorf("unknown mode %q", mode)
}

// FollowUp returns false for the same reason as Codex: sessions share one home
// folder, so resuming "the latest" is unsafe. Live mode resumes by thread id.
func (ollama) FollowUp(prompt, mode, ref string) ([]string, bool) { return nil, false }

// StartLive starts codex app-server pointed at the configured Ollama endpoint
// so turns stream events, support live steering, and can resume by thread id.
func (o ollama) StartLive(opt LiveOptions) ([]string, LiveDriver, error) {
	if opt.Mode != HandsOff {
		return nil, nil, errNotUnattended
	}
	cfgArgs, err := o.configArgs()
	if err != nil {
		return nil, nil, err
	}
	dir := opt.Dir
	if dir == "" {
		dir = "/workspace"
	}
	argv := append([]string{"codex", "app-server"}, cfgArgs...)
	return argv, &codexLive{dir: dir, model: o.Model, resume: opt.Resume, fallback: opt.Fallback, kinds: map[int]string{}}, nil
}

// explainCodexError adds a plain hint to a Codex error when Ollama answered
// that the request needs an Ollama account. Ollama says this for its hosted
// web search and for cloud models, even when the chat model itself runs on the
// owner's own server, so the bare message reads as if the local model were at
// fault.
func explainCodexError(msg string) string {
	low := strings.ToLower(msg)
	if !strings.Contains(low, "requires an ollama account") && !strings.Contains(low, "sign in to ollama") {
		return msg
	}
	return "Ollama says this needs an Ollama account. That is usually its hosted web search (or a cloud model), not your local model. " +
		"Run `ollama signin` on the Ollama host and try again. Ollama said: " + msg
}
