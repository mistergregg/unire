// Package websearch is web search and page fetching for agents. Agents ask
// Unire (`unire search`, `unire fetch`), and the Unire server does the work
// with the providers the owner set up, so API keys and access to the owner's
// network never reach the sandbox. Providers are tried in the owner's order;
// one that fails or finds nothing is skipped and the next is tried.
package websearch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Result is one search hit.
type Result struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

// Options are what a search or fetch is asked for.
type Options struct {
	Count      int           // results wanted (1 to MaxCount)
	SafeSearch bool          // ask the engine to filter adult results
	Language   string        // such as "en"; empty is the engine's default
	Timeout    time.Duration // for each provider
	MaxChars   int           // longest page text returned by a fetch
}

// Limits and defaults.
const (
	MaxCount        = 10
	DefaultCount    = 5
	DefaultTimeout  = 15 * time.Second
	DefaultMaxChars = 20000
	maxQuery        = 400
	maxSnippet      = 400
	maxResponse     = 4 << 20 // most bytes read from a provider's answer
)

// Normalize fills in what a caller left out and keeps the rest in range.
func (o Options) Normalize() Options {
	if o.Count < 1 {
		o.Count = DefaultCount
	}
	if o.Count > MaxCount {
		o.Count = MaxCount
	}
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	if o.MaxChars < 500 {
		o.MaxChars = DefaultMaxChars
	}
	o.Language = strings.TrimSpace(o.Language)
	return o
}

// Provider is a search engine.
type Provider interface {
	Name() string // as shown to the owner
	Search(ctx context.Context, query string, o Options) ([]Result, error)
}

// Page is a fetched page as text.
type Page struct {
	Title    string
	URL      string
	Markdown string
}

// Reader turns a URL into text.
type Reader interface {
	Name() string
	Fetch(ctx context.Context, pageURL string, o Options) (Page, error)
}

// Attempt is what happened with one provider, for the answer's footer and for
// the owner to see why one was skipped.
type Attempt struct {
	Provider string
	Err      error // nil: it answered
	Empty    bool  // it answered with nothing
}

// ErrNone is returned when no provider is set up.
var ErrNone = errors.New("no provider is set up")

// Search tries each provider in order and returns the first answer that has
// results, with the name of the provider that gave it and what happened to the
// ones before it.
func Search(ctx context.Context, providers []Provider, query string, o Options) ([]Result, string, []Attempt, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, "", nil, errors.New("the search is empty")
	}
	if len([]rune(query)) > maxQuery {
		query = string([]rune(query)[:maxQuery])
	}
	if len(providers) == 0 {
		return nil, "", nil, ErrNone
	}
	o = o.Normalize()
	var attempts []Attempt
	for _, p := range providers {
		if ctx.Err() != nil {
			return nil, "", attempts, ctx.Err()
		}
		pctx, cancel := context.WithTimeout(ctx, o.Timeout)
		res, err := p.Search(pctx, query, o)
		cancel()
		res = clean(res, o.Count)
		switch {
		case err != nil:
			attempts = append(attempts, Attempt{Provider: p.Name(), Err: err})
		case len(res) == 0:
			attempts = append(attempts, Attempt{Provider: p.Name(), Empty: true})
		default:
			return res, p.Name(), append(attempts, Attempt{Provider: p.Name()}), nil
		}
	}
	return nil, "", attempts, nil
}

// Fetch tries each reader in order and returns the first page with text.
func Fetch(ctx context.Context, readers []Reader, rawURL string, o Options) (Page, []Attempt, error) {
	u, err := CheckURL(rawURL)
	if err != nil {
		return Page{}, nil, err
	}
	if len(readers) == 0 {
		return Page{}, nil, ErrNone
	}
	o = o.Normalize()
	var attempts []Attempt
	for _, r := range readers {
		if ctx.Err() != nil {
			return Page{}, attempts, ctx.Err()
		}
		pctx, cancel := context.WithTimeout(ctx, o.Timeout)
		page, err := r.Fetch(pctx, u.String(), o)
		cancel()
		switch {
		case err != nil:
			attempts = append(attempts, Attempt{Provider: r.Name(), Err: err})
		case strings.TrimSpace(page.Markdown) == "":
			attempts = append(attempts, Attempt{Provider: r.Name(), Empty: true})
		default:
			if page.URL == "" {
				page.URL = u.String()
			}
			return page, append(attempts, Attempt{Provider: r.Name()}), nil
		}
	}
	return Page{}, attempts, nil
}

// CheckURL accepts an http or https address with a host and no user name.
func CheckURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, fmt.Errorf("%q is not an http:// or https:// address", clip(raw, 100))
	}
	if u.User != nil {
		return nil, errors.New("an address with a user name or password is not allowed")
	}
	return u, nil
}

// clean drops hits without an address, shortens snippets and keeps count.
func clean(in []Result, count int) []Result {
	out := make([]Result, 0, len(in))
	seen := map[string]bool{}
	for _, r := range in {
		r.URL = strings.TrimSpace(r.URL)
		if u, err := CheckURL(r.URL); err != nil || seen[u.String()] {
			continue
		}
		seen[r.URL] = true
		r.Title = oneLine(r.Title, 200)
		r.Snippet = oneLine(r.Snippet, maxSnippet)
		if r.Title == "" {
			r.Title = r.URL
		}
		out = append(out, r)
		if len(out) == count {
			break
		}
	}
	return out
}

// FormatResults is the answer the agent reads.
func FormatResults(query, provider string, res []Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Search results for %q (from %s):\n", query, provider)
	for i, r := range res {
		fmt.Fprintf(&b, "\n%d. %s\n   %s\n", i+1, r.Title, r.URL)
		if r.Snippet != "" {
			fmt.Fprintf(&b, "   %s\n", r.Snippet)
		}
	}
	b.WriteString("\nOpen one with: unire fetch <address>\n")
	return b.String()
}

// FormatPage is the answer to a fetch: the text, cut at max characters.
func FormatPage(p Page, provider string, max int) string {
	text := strings.TrimSpace(p.Markdown)
	runes := []rune(text)
	note := ""
	if len(runes) > max {
		note = fmt.Sprintf("\n\n[Cut here: %d more characters. The page continues; fetch a more specific address if you need the rest.]", len(runes)-max)
		text = string(runes[:max])
	}
	head := "Source: " + p.URL + " (via " + provider + ")\n"
	if t := oneLine(p.Title, 200); t != "" {
		head = "# " + t + "\n" + head
	}
	return head + "\n" + text + note + "\n"
}

// Failure explains why nothing answered, one line for each provider.
func Failure(what string, attempts []Attempt) string {
	var b strings.Builder
	b.WriteString(what + " found nothing.\n")
	for _, a := range attempts {
		switch {
		case a.Err != nil:
			fmt.Fprintf(&b, "- %s: %s\n", a.Provider, oneLine(a.Err.Error(), 300))
		case a.Empty:
			fmt.Fprintf(&b, "- %s: no results\n", a.Provider)
		}
	}
	return b.String()
}

// oneLine collapses white space and cuts at max runes.
func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// get does one request and reads the answer, no more than maxResponse bytes.
func get(ctx context.Context, c *http.Client, req *http.Request) ([]byte, int, error) {
	resp, err := c.Do(req.WithContext(ctx))
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, err := readLimited(resp, maxResponse)
	return b, resp.StatusCode, err
}
