package websearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func readLimited(resp *http.Response, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("the answer is over %d MB", max>>20)
	}
	return b, nil
}

func httpClient(c *http.Client) *http.Client {
	if c != nil {
		return c
	}
	return http.DefaultClient
}

// statusError describes a refusal in words the owner can act on.
func statusError(code int, body []byte) error {
	msg := oneLine(string(body), 160)
	switch code {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("refused (%d): check the key or address. %s", code, msg)
	case http.StatusTooManyRequests:
		return fmt.Errorf("too many requests (429): %s", msg)
	}
	return fmt.Errorf("answered %d: %s", code, msg)
}

// SearXNG is a SearXNG server, the owner's or the one Unire runs.
type SearXNG struct {
	Label   string
	BaseURL string
	Client  *http.Client
}

func (s SearXNG) Name() string { return s.Label }

func (s SearXNG) Search(ctx context.Context, q string, o Options) ([]Result, error) {
	v := url.Values{"q": {q}, "format": {"json"}, "pageno": {"1"}}
	if o.SafeSearch {
		v.Set("safesearch", "2")
	} else {
		v.Set("safesearch", "0")
	}
	if o.Language != "" {
		v.Set("language", o.Language)
	}
	req, err := http.NewRequest(http.MethodGet, strings.TrimRight(s.BaseURL, "/")+"/search?"+v.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	body, code, err := get(ctx, httpClient(s.Client), req)
	if err != nil {
		return nil, err
	}
	if code == http.StatusForbidden {
		return nil, errors.New("SearXNG refused the JSON format: add json to search.formats in its settings.yml")
	}
	if code != http.StatusOK {
		return nil, statusError(code, body)
	}
	var out struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, errors.New("SearXNG did not answer with JSON")
	}
	res := make([]Result, 0, len(out.Results))
	for _, r := range out.Results {
		res = append(res, Result{Title: r.Title, URL: r.URL, Snippet: r.Content})
	}
	return res, nil
}

// Google is Google's Programmable Search Engine (the Custom Search JSON API).
type Google struct {
	Label   string
	Key     string
	CX      string // the search engine id
	BaseURL string // default https://www.googleapis.com
	Client  *http.Client
}

func (g Google) Name() string { return g.Label }

func (g Google) Search(ctx context.Context, q string, o Options) ([]Result, error) {
	base := g.BaseURL
	if base == "" {
		base = "https://www.googleapis.com"
	}
	n := o.Count
	if n > 10 {
		n = 10 // the API's limit for one request
	}
	v := url.Values{"key": {g.Key}, "cx": {g.CX}, "q": {q}, "num": {strconv.Itoa(n)}}
	if o.SafeSearch {
		v.Set("safe", "active")
	}
	if o.Language != "" {
		v.Set("lr", "lang_"+strings.ToLower(strings.SplitN(o.Language, "-", 2)[0]))
	}
	req, err := http.NewRequest(http.MethodGet, strings.TrimRight(base, "/")+"/customsearch/v1?"+v.Encode(), nil)
	if err != nil {
		return nil, err
	}
	body, code, err := get(ctx, httpClient(g.Client), req)
	if err != nil {
		return nil, redactKey(err, g.Key)
	}
	var out struct {
		Items []struct {
			Title   string `json:"title"`
			Link    string `json:"link"`
			Snippet string `json:"snippet"`
		} `json:"items"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &out)
	if code != http.StatusOK {
		if out.Error.Message != "" {
			return nil, fmt.Errorf("Google answered %d: %s", code, oneLine(out.Error.Message, 200))
		}
		return nil, statusError(code, body)
	}
	res := make([]Result, 0, len(out.Items))
	for _, it := range out.Items {
		res = append(res, Result{Title: it.Title, URL: it.Link, Snippet: it.Snippet})
	}
	return res, nil
}

// OllamaSearch is Ollama's hosted web search, which needs an API key from an
// ollama.com account (POST /api/web_search with a bearer key).
type OllamaSearch struct {
	Label   string
	Key     string
	BaseURL string // default https://ollama.com
	Client  *http.Client
}

func (s OllamaSearch) Name() string { return s.Label }

func (s OllamaSearch) Search(ctx context.Context, q string, o Options) ([]Result, error) {
	base := s.BaseURL
	if base == "" {
		base = "https://ollama.com"
	}
	payload, _ := json.Marshal(map[string]any{"query": q, "max_results": o.Count})
	req, err := http.NewRequest(http.MethodPost, strings.TrimRight(base, "/")+"/api/web_search", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.Key)
	body, code, err := get(ctx, httpClient(s.Client), req)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, statusError(code, body)
	}
	var out struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
			Snippet string `json:"snippet"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, errors.New("the Ollama server did not answer with JSON")
	}
	res := make([]Result, 0, len(out.Results))
	for _, r := range out.Results {
		text := r.Content
		if text == "" {
			text = r.Snippet
		}
		res = append(res, Result{Title: r.Title, URL: r.URL, Snippet: text})
	}
	return res, nil
}

// redactKey stops a request error, which carries the address, from showing the key.
func redactKey(err error, key string) error {
	if key == "" || err == nil {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), key, "***"))
}
