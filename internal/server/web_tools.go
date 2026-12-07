package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/mistergregg/unire/internal/egress"
	"github.com/mistergregg/unire/internal/websearch"
)

// Web search for agents (internal/websearch). The owner sets up providers in a
// priority order, one list for search and one for reading pages; the agent runs
// `unire search` and `unire fetch`, and Unire does the request. Keys stay in the
// vault and the requests are made here, not in the sandbox, so neither the keys
// nor the owner's network are reachable from it.
//
// The configuration is one JSON setting, "websearch", with each provider's secret
// in the vault as websearch.<provider id>. It is not offered to agents until it
// is set up: the Web search add-on is on, or an external provider is ready.

// The add-on whose service is the built-in search engine (see docs/addon-settings.md).
const (
	webAddonID      = "web-search"
	webAddonService = "search"
)

// Provider kinds.
const (
	kindAddonSearXNG = "addon-searxng" // the SearXNG container of the Web search add-on
	kindSearXNG      = "searxng"       // the owner's SearXNG
	kindGoogle       = "google"        // Programmable Search Engine
	kindOllama       = "ollama"        // Ollama's hosted search, with an ollama.com key
	kindJina         = "jina"          // a Jina reader server
	kindBuiltin      = "builtin"       // Unire reads the page itself
)

var searchKinds = map[string]string{
	kindAddonSearXNG: "SearXNG (built-in)", kindSearXNG: "SearXNG", kindGoogle: "Google Programmable Search", kindOllama: "Ollama hosted search",
}
var fetchKinds = map[string]string{kindJina: "Jina reader", kindBuiltin: "Built-in reader"}

type wsProvider struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Name    string `json:"name,omitempty"`
	Enabled bool   `json:"enabled"`
	URL     string `json:"url,omitempty"` // the server's address; for google and ollama only to use another host
	CX      string `json:"cx,omitempty"`  // google: the search engine id
}

type wsConfig struct {
	Search         []wsProvider `json:"search"`
	Fetch          []wsProvider `json:"fetch"`
	Count          int          `json:"count"`
	SafeSearch     bool         `json:"safeSearch"`
	Language       string       `json:"language"`
	TimeoutSeconds int          `json:"timeoutSeconds"`
	MaxChars       int          `json:"maxChars"`
}

func defaultWSConfig() wsConfig {
	return wsConfig{
		Search:         []wsProvider{{ID: "builtin", Kind: kindAddonSearXNG, Enabled: true}},
		Fetch:          []wsProvider{{ID: "builtin", Kind: kindBuiltin, Enabled: true}},
		Count:          websearch.DefaultCount,
		SafeSearch:     true,
		TimeoutSeconds: int(websearch.DefaultTimeout / time.Second),
		MaxChars:       websearch.DefaultMaxChars,
	}
}

func (c wsConfig) options() websearch.Options {
	return websearch.Options{Count: c.Count, SafeSearch: c.SafeSearch, Language: c.Language,
		Timeout: time.Duration(c.TimeoutSeconds) * time.Second, MaxChars: c.MaxChars}.Normalize()
}

var wsIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,29}$`)

// validate checks a configuration the owner sends, filling in what they left out.
func (c *wsConfig) validate() error {
	def := defaultWSConfig()
	if c.Count == 0 {
		c.Count = def.Count
	}
	if c.TimeoutSeconds == 0 {
		c.TimeoutSeconds = def.TimeoutSeconds
	}
	if c.MaxChars == 0 {
		c.MaxChars = def.MaxChars
	}
	c.Language = strings.TrimSpace(c.Language)
	switch {
	case c.Count < 1 || c.Count > websearch.MaxCount:
		return fmt.Errorf("the number of results must be 1 to %d", websearch.MaxCount)
	case c.TimeoutSeconds < 3 || c.TimeoutSeconds > 60:
		return errors.New("the timeout must be 3 to 60 seconds")
	case c.MaxChars < 500 || c.MaxChars > 100000:
		return errors.New("the page length must be 500 to 100000 characters")
	case len(c.Language) > 20:
		return errors.New("the language is too long")
	}
	for _, list := range []struct {
		name  string
		items []wsProvider
		kinds map[string]string
	}{{"search", c.Search, searchKinds}, {"fetch", c.Fetch, fetchKinds}} {
		if len(list.items) > 10 {
			return fmt.Errorf("at most 10 providers in the %s list", list.name)
		}
		seen := map[string]bool{}
		for i := range list.items {
			p := &list.items[i]
			p.Name, p.URL, p.CX = strings.TrimSpace(p.Name), strings.TrimSpace(p.URL), strings.TrimSpace(p.CX)
			if !wsIDRe.MatchString(p.ID) {
				return fmt.Errorf("provider id %q must be lower case letters, digits and dashes", p.ID)
			}
			if seen[p.ID] {
				return fmt.Errorf("provider id %q is used twice in the %s list", p.ID, list.name)
			}
			seen[p.ID] = true
			if _, ok := list.kinds[p.Kind]; !ok {
				return fmt.Errorf("%q is not a kind of %s provider", p.Kind, list.name)
			}
			if len(p.Name) > 60 || len(p.CX) > 200 {
				return fmt.Errorf("provider %q: the name or engine id is too long", p.ID)
			}
			if p.URL != "" {
				if u, err := url.Parse(p.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || len(p.URL) > 300 {
					return fmt.Errorf("provider %q: the address must be an http:// or https:// address", p.ID)
				}
			}
			if p.Kind == kindSearXNG && p.URL == "" && p.Enabled {
				return fmt.Errorf("provider %q needs the address of the SearXNG server", p.ID)
			}
			if p.Kind == kindJina && p.URL == "" && p.Enabled {
				return fmt.Errorf("provider %q needs the address of the Jina reader", p.ID)
			}
		}
	}
	return nil
}

var wsMu sync.Mutex // one change to the configuration at a time

func (s *Server) wsConfig() wsConfig {
	v, ok, _ := s.store.Setting("websearch")
	if !ok || strings.TrimSpace(v) == "" {
		return defaultWSConfig()
	}
	var c wsConfig
	if json.Unmarshal([]byte(v), &c) != nil {
		return defaultWSConfig()
	}
	if c.validate() != nil {
		return defaultWSConfig()
	}
	return c
}

func wsSecretName(id string) string { return "websearch." + id }

func (p wsProvider) label() string {
	if p.Name != "" {
		return p.Name
	}
	if n, ok := searchKinds[p.Kind]; ok {
		return n
	}
	return fetchKinds[p.Kind]
}

// status says whether a provider can be used now, and if not, what is missing.
func (s *Server) wsStatus(p wsProvider) (ready bool, why string) {
	hasKey := s.vault.Has(wsSecretName(p.ID))
	switch p.Kind {
	case kindAddonSearXNG:
		if !s.webAddonOn() {
			return false, "turn on the Web search add-on"
		}
		if _, ok := s.addonServiceURL(webAddonID, webAddonService); !ok {
			return false, "the built-in search is not running yet"
		}
	case kindSearXNG, kindJina:
		if p.URL == "" {
			return false, "needs an address"
		}
	case kindGoogle:
		if !hasKey || p.CX == "" {
			return false, "needs an API key and a search engine id"
		}
	case kindOllama:
		if !hasKey {
			return false, "needs an ollama.com API key"
		}
	}
	return true, ""
}

func (s *Server) webAddonOn() bool {
	for _, a := range s.enabledAddons() {
		if a.ID == webAddonID {
			return true
		}
	}
	return false
}

// webOffered: agents get the search and fetch tools when the Web search add-on
// is on, or an external search provider is ready. Until then nothing changes.
func (s *Server) webOffered() bool {
	if s.webAddonOn() {
		return true
	}
	for _, p := range s.wsConfig().Search {
		if p.Enabled && p.Kind != kindAddonSearXNG {
			if ok, _ := s.wsStatus(p); ok {
				return true
			}
		}
	}
	return false
}

// webClient is for the providers the owner set up, which may be on their network.
func (s *Server) webClient() *http.Client {
	if s.httpClient != nil {
		return s.httpClient
	}
	return http.DefaultClient
}

// webFetchClient reads pages an agent chose, so it refuses private addresses (the
// rule of a sandbox in Internet only mode, with the owner's allowed addresses),
// on every redirect too.
func (s *Server) webFetchClient() *http.Client {
	if s.httpClient != nil {
		return s.httpClient
	}
	return &http.Client{
		Timeout: 45 * time.Second,
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         egress.GuardedDialContext(allowedEntries(s.allowList())),
			TLSHandshakeTimeout: 10 * time.Second,
			MaxIdleConns:        0,
			DisableKeepAlives:   true,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
}

// searchProviders are the enabled search providers in order, and what was
// skipped because it is not set up.
func (s *Server) searchProviders(c wsConfig) ([]websearch.Provider, []websearch.Attempt) {
	var out []websearch.Provider
	var skipped []websearch.Attempt
	for _, p := range c.Search {
		if !p.Enabled {
			continue
		}
		if ok, why := s.wsStatus(p); !ok {
			skipped = append(skipped, websearch.Attempt{Provider: p.label(), Err: errors.New(why)})
			continue
		}
		key, _ := s.vault.Get(wsSecretName(p.ID))
		switch p.Kind {
		case kindAddonSearXNG:
			u, _ := s.addonServiceURL(webAddonID, webAddonService)
			out = append(out, websearch.SearXNG{Label: p.label(), BaseURL: u, Client: s.webClient()})
		case kindSearXNG:
			out = append(out, websearch.SearXNG{Label: p.label(), BaseURL: p.URL, Client: s.webClient()})
		case kindGoogle:
			out = append(out, websearch.Google{Label: p.label(), Key: key, CX: p.CX, BaseURL: p.URL, Client: s.webClient()})
		case kindOllama:
			out = append(out, websearch.OllamaSearch{Label: p.label(), Key: key, BaseURL: p.URL, Client: s.webClient()})
		}
	}
	return out, skipped
}

func (s *Server) pageReaders(c wsConfig) ([]websearch.Reader, []websearch.Attempt) {
	var out []websearch.Reader
	var skipped []websearch.Attempt
	for _, p := range c.Fetch {
		if !p.Enabled {
			continue
		}
		if ok, why := s.wsStatus(p); !ok {
			skipped = append(skipped, websearch.Attempt{Provider: p.label(), Err: errors.New(why)})
			continue
		}
		switch p.Kind {
		case kindJina:
			key, _ := s.vault.Get(wsSecretName(p.ID))
			out = append(out, websearch.Jina{Label: p.label(), BaseURL: p.URL, Key: key, Client: s.webClient()})
		case kindBuiltin:
			out = append(out, websearch.Builtin{Label: p.label(), Client: s.webFetchClient()})
		}
	}
	return out, skipped
}

// webTools answers the agent's search and fetch tools.
type webTools struct{ s *Server }

func (w webTools) Offered() bool { return w.s.webOffered() }

func (w webTools) Call(ctx context.Context, tool, args string) string {
	c := w.s.wsConfig()
	o := c.options()
	args = strings.TrimSpace(args)
	switch tool {
	case "search":
		q := strings.Trim(args, `"'`)
		providers, skipped := w.s.searchProviders(c)
		if len(providers) == 0 {
			return noProviderText("Web search", skipped)
		}
		res, used, attempts, err := websearch.Search(ctx, providers, q, o)
		if err != nil {
			return "unire: " + err.Error()
		}
		if len(res) == 0 {
			return websearch.Failure("The search", append(skipped, attempts...))
		}
		return websearch.FormatResults(q, used, res)
	case "fetch":
		addr := ""
		if f := strings.Fields(args); len(f) > 0 {
			addr = strings.Trim(f[0], `"'`)
		}
		readers, skipped := w.s.pageReaders(c)
		if len(readers) == 0 {
			return noProviderText("Reading pages", skipped)
		}
		page, attempts, err := websearch.Fetch(ctx, readers, addr, o)
		if err != nil {
			return "unire: " + err.Error()
		}
		if page.Markdown == "" {
			return websearch.Failure("Reading that page", append(skipped, attempts...))
		}
		used := attempts[len(attempts)-1].Provider
		return websearch.FormatPage(page, used, o.MaxChars)
	}
	return "This tool is not available in this conversation."
}

func noProviderText(what string, skipped []websearch.Attempt) string {
	msg := what + " is not set up in Unire. Tell the owner if you need it; go on without it.\n"
	for _, a := range skipped {
		msg += "- " + a.Provider + ": " + a.Err.Error() + "\n"
	}
	return msg
}

// ---- settings API ----

type wsProviderView struct {
	wsProvider
	Label  string `json:"label"`
	HasKey bool   `json:"hasKey"`
	Ready  bool   `json:"ready"`
	Why    string `json:"why,omitempty"`
}

func (s *Server) wsViews(items []wsProvider) []wsProviderView {
	out := make([]wsProviderView, 0, len(items))
	for _, p := range items {
		ready, why := s.wsStatus(p)
		out = append(out, wsProviderView{p, p.label(), s.vault.Has(wsSecretName(p.ID)), ready, why})
	}
	return out
}

func (s *Server) getWebSearch(w http.ResponseWriter, _ *http.Request) {
	c := s.wsConfig()
	writeJSON(w, http.StatusOK, map[string]any{
		"search": s.wsViews(c.Search), "fetch": s.wsViews(c.Fetch),
		"count": c.Count, "safeSearch": c.SafeSearch, "language": c.Language,
		"timeoutSeconds": c.TimeoutSeconds, "maxChars": c.MaxChars,
		"offered": s.webOffered(),
		"kinds":   map[string]any{"search": searchKinds, "fetch": fetchKinds},
	})
}

// putWebSearch saves the configuration. keys sets a provider's secret (an empty
// one leaves it); clearKeys removes some. A provider that is no longer listed
// loses its secret.
func (s *Server) putWebSearch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		wsConfig
		// SafeSearch shadows the embedded bool so that leaving it out keeps the default (on).
		SafeSearch *bool             `json:"safeSearch"`
		Keys       map[string]string `json:"keys"`
		ClearKeys  []string          `json:"clearKeys"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	c := req.wsConfig
	c.SafeSearch = req.SafeSearch == nil || *req.SafeSearch
	// A list left out of the request keeps its default; an empty list ([]) means none.
	if c.Search == nil {
		c.Search = defaultWSConfig().Search
	}
	if c.Fetch == nil {
		c.Fetch = defaultWSConfig().Fetch
	}
	if err := c.validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	ids := map[string]bool{}
	for _, list := range [][]wsProvider{c.Search, c.Fetch} {
		for _, p := range list {
			ids[p.ID] = true
		}
	}
	for id, key := range req.Keys {
		if !ids[id] {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("a key for %q, which is not a provider in the lists", id))
			return
		}
		if len(strings.TrimSpace(key)) > 500 {
			writeErr(w, http.StatusBadRequest, "a key is too long")
			return
		}
	}
	wsMu.Lock()
	defer wsMu.Unlock()
	raw, _ := json.Marshal(c)
	if err := s.store.SetSetting("websearch", string(raw)); err != nil {
		serverError(w)
		return
	}
	for id, key := range req.Keys {
		if key = strings.TrimSpace(key); key != "" {
			if err := s.vault.Set(wsSecretName(id), key); err != nil {
				serverError(w)
				return
			}
		}
	}
	for _, id := range req.ClearKeys {
		if _, setNow := req.Keys[id]; !setNow || strings.TrimSpace(req.Keys[id]) == "" {
			_ = s.vault.Delete(wsSecretName(id))
		}
	}
	for _, name := range s.vault.Names() {
		if id, ok := strings.CutPrefix(name, "websearch."); ok && !ids[id] {
			_ = s.vault.Delete(name)
		}
	}
	s.getWebSearch(w, r)
}

// testWebSearch runs one search or page fetch with the saved configuration and
// returns what an agent would be told, so the owner can check their setup.
func (s *Server) testWebSearch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Tool string `json:"tool"`
		Args string `json:"args"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Tool != "search" && req.Tool != "fetch" {
		writeErr(w, http.StatusBadRequest, "the tool must be search or fetch")
		return
	}
	req.Args = strings.TrimSpace(req.Args)
	if req.Args == "" || len(req.Args) > 2000 {
		writeErr(w, http.StatusBadRequest, "give something to search for, or a page address")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, map[string]string{"answer": webTools{s}.Call(ctx, req.Tool, req.Args)})
}
