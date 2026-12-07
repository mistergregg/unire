package websearch

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strings"
)

// Jina is a Jina reader server (r.jina.ai, or the owner's own): asked for
// <server>/<page address>, it answers with the page as markdown.
type Jina struct {
	Label   string
	BaseURL string
	Key     string // optional, for the hosted reader
	Client  *http.Client
}

func (j Jina) Name() string { return j.Label }

func (j Jina) Fetch(ctx context.Context, pageURL string, o Options) (Page, error) {
	req, err := http.NewRequest(http.MethodGet, strings.TrimRight(j.BaseURL, "/")+"/"+pageURL, nil)
	if err != nil {
		return Page{}, err
	}
	req.Header.Set("Accept", "text/plain")
	req.Header.Set("X-Return-Format", "markdown")
	if j.Key != "" {
		req.Header.Set("Authorization", "Bearer "+j.Key)
	}
	body, code, err := get(ctx, httpClient(j.Client), req)
	if err != nil {
		return Page{}, err
	}
	if code != http.StatusOK {
		return Page{}, statusError(code, body)
	}
	return parseJina(string(body), pageURL), nil
}

// parseJina reads the reader's answer, which starts with "Title:" and
// "URL Source:" lines and then "Markdown Content:".
func parseJina(text, pageURL string) Page {
	p := Page{URL: pageURL}
	head, content, found := strings.Cut(text, "Markdown Content:")
	if !found {
		p.Markdown = strings.TrimSpace(text)
		return p
	}
	for _, line := range strings.Split(head, "\n") {
		if v, ok := strings.CutPrefix(line, "Title:"); ok {
			p.Title = strings.TrimSpace(v)
		}
	}
	p.Markdown = strings.TrimSpace(content)
	return p
}

// Builtin fetches the page itself and takes the readable text out of it. It
// needs no server, but a page that only shows its content after JavaScript
// runs comes back thin or empty.
type Builtin struct {
	Label string
	// Client does the request. The owner's allowed addresses are enforced by
	// its dialer (the caller builds it), so a page cannot send it to a service
	// on the owner's network, including by redirect.
	Client *http.Client
}

func (b Builtin) Name() string { return b.Label }

const builtinMaxBody = 3 << 20

func (b Builtin) Fetch(ctx context.Context, pageURL string, o Options) (Page, error) {
	req, err := http.NewRequest(http.MethodGet, pageURL, nil)
	if err != nil {
		return Page{}, err
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain;q=0.9,*/*;q=0.1")
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; UnireFetch/1.0)")
	resp, err := httpClient(b.Client).Do(req.WithContext(ctx))
	if err != nil {
		return Page{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Page{}, fmt.Errorf("the page answered %d", resp.StatusCode)
	}
	body, err := readLimited(resp, builtinMaxBody)
	if err != nil {
		return Page{}, errors.New("the page is over 3 MB")
	}
	kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	final := pageURL
	if resp.Request != nil && resp.Request.URL != nil {
		final = resp.Request.URL.String()
	}
	switch {
	case kind == "" || kind == "text/html" || kind == "application/xhtml+xml":
		title, md := Extract(string(body), final)
		return Page{Title: title, URL: final, Markdown: md}, nil
	case strings.HasPrefix(kind, "text/") || kind == "application/json" || kind == "application/xml":
		return Page{URL: final, Markdown: strings.TrimSpace(string(body))}, nil
	}
	return Page{}, fmt.Errorf("a %s file cannot be read as text", kind)
}
