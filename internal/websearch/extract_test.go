package websearch

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

const articlePage = `<!doctype html><html><head><title>Echo Studio - Specs | Shop</title>
<meta property="og:title" content="Echo Studio specifications">
<style>body{color:red}</style><script>var tracking = "do not show";</script></head>
<body>
<header><a href="/">Shop</a> <a href="/cart">Cart</a></header>
<nav><ul><li><a href="/a">Speakers</a></li><li><a href="/b">Displays</a></li><li><a href="/c">Cameras</a></li></ul></nav>
<main>
<article>
<h1>Echo Studio</h1>
<p>The Echo Studio is <strong>206 mm</strong> wide and weighs 3.5 kg. See the <a href="/manual#top">manual</a> or
<a href="https://example.org/ext">the review</a>. <a href="javascript:void(0)">Share</a></p>
<h2>Ports</h2>
<ul><li>Power: <code>DC jack</code> at the back</li><li>Audio in: 3.5 mm</li><li>Nested<ul><li>inner item</li></ul></li></ul>
<ol><li>First</li><li>Second</li></ol>
<blockquote><p>A quoted sentence.</p></blockquote>
<pre>line one
  line two</pre>
<table><tr><th>Size</th><th>Value</th></tr><tr><td>Width</td><td>206 mm</td></tr></table>
<img src="x.png" alt="photo">
<p style="display:none" hidden>hidden text</p>
<p>This paragraph has enough words so that the article is clearly the real content of the page and not a stub, which is what the picker checks for before it prefers an article over the whole body of the page. Lorem ipsum dolor sit amet, consectetur adipiscing elit, sed do eiusmod tempor incididunt ut labore et dolore magna aliqua.</p>
</article>
</main>
<aside><p>Related: buy more things</p></aside>
<footer><p>Copyright Shop</p></footer>
<form><input name="q"><button>Search</button></form>
</body></html>`

func TestExtractKeepsTheArticleAndDropsTheFurniture(t *testing.T) {
	title, md := Extract(articlePage, "https://shop.test/products/echo")
	if title != "Echo Studio specifications" {
		t.Errorf("title = %q", title)
	}
	for _, want := range []string{
		"# Echo Studio", "**206 mm**", "[manual](https://shop.test/manual)", "[the review](https://example.org/ext)",
		"## Ports", "- Power: `DC jack` at the back", "- Audio in: 3.5 mm", "  - inner item",
		"1. First", "2. Second", "> A quoted sentence.", "```\nline one\n  line two\n```", "Size | Value", "Width | 206 mm",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in:\n%s", want, md)
		}
	}
	for _, gone := range []string{"tracking", "color:red", "Speakers", "Cart", "Copyright", "Related", "hidden text", "photo", "javascript", "#top"} {
		if strings.Contains(md, gone) {
			t.Errorf("%q should not be in:\n%s", gone, md)
		}
	}
	if !strings.Contains(md, "[the review](https://example.org/ext).") || !strings.Contains(md, "- Nested\n  - inner item") {
		t.Errorf("punctuation after a link or a nested list is off:\n%s", md)
	}
	if strings.Contains(md, "\n\n\n") {
		t.Errorf("more than one blank line in a row:\n%s", md)
	}
}

func TestExtractFallsBackToTheBodyAndFindsATitle(t *testing.T) {
	title, md := Extract(`<html><body><h1>Plain page</h1><p>Some <em>plain</em> text.</p><div><a href="/x">Home</a> <a href="/y">About</a></div></body></html>`, "https://p.test/")
	if title != "Plain page" || !strings.Contains(md, "Some *plain* text.") {
		t.Errorf("%q\n%s", title, md)
	}
	if strings.Contains(md, "Home") {
		t.Errorf("a link-only block was kept:\n%s", md)
	}
	if _, md := Extract("", "https://p.test/"); md != "" {
		t.Errorf("empty page gave %q", md)
	}
	if _, md := Extract("<html><body><script>x</script></body></html>", "https://p.test/"); md != "" {
		t.Errorf("a page with no text gave %q", md)
	}
}

func TestBuiltinFetch(t *testing.T) {
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(articlePage))
		case "/old":
			http.Redirect(w, r, "/page", http.StatusFound)
		case "/notes.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("plain notes\n"))
		case "/file.pdf":
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write([]byte("%PDF"))
		case "/big":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(strings.Repeat("x", 4<<20)))
		default:
			http.NotFound(w, r)
		}
	})
	b := Builtin{Label: "built-in", Client: s.Client()}
	ctx := context.Background()
	p, err := b.Fetch(ctx, s.URL+"/old", Options{}.Normalize())
	if err != nil || !strings.Contains(p.Markdown, "# Echo Studio") || p.URL != s.URL+"/page" || p.Title != "Echo Studio specifications" {
		t.Fatalf("%+v %v", p, err)
	}
	if p, err := b.Fetch(ctx, s.URL+"/notes.txt", Options{}.Normalize()); err != nil || p.Markdown != "plain notes" {
		t.Errorf("text: %+v %v", p, err)
	}
	if _, err := b.Fetch(ctx, s.URL+"/file.pdf", Options{}.Normalize()); err == nil || !strings.Contains(err.Error(), "application/pdf") {
		t.Errorf("pdf err = %v", err)
	}
	if _, err := b.Fetch(ctx, s.URL+"/missing", Options{}.Normalize()); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("404 err = %v", err)
	}
	if _, err := b.Fetch(ctx, s.URL+"/big", Options{}.Normalize()); err == nil || !strings.Contains(err.Error(), "3 MB") {
		t.Errorf("big err = %v", err)
	}
}
