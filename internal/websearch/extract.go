package websearch

import (
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Extract takes the readable part of an HTML page and writes it as markdown.
// It keeps headings, paragraphs, lists, links, code, quotes and simple
// tables, and drops menus, scripts, forms, footers and other page furniture.
// base is the page's address, to make links absolute.
func Extract(page, base string) (title, markdown string) {
	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		return "", ""
	}
	baseURL, _ := url.Parse(base)
	title = pageTitle(doc)
	prune(doc)
	root := pickRoot(doc)
	if root == nil {
		return title, ""
	}
	w := &mdWriter{base: baseURL}
	w.node(root)
	md := w.String()
	if title == "" {
		title = firstHeading(root)
	}
	return title, md
}

// dropped elements are never part of the readable text.
var dropped = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Noscript: true, atom.Template: true, atom.Iframe: true,
	atom.Svg: true, atom.Canvas: true, atom.Form: true, atom.Nav: true, atom.Header: true,
	atom.Footer: true, atom.Aside: true, atom.Button: true, atom.Input: true, atom.Select: true,
	atom.Textarea: true, atom.Dialog: true, atom.Audio: true, atom.Video: true, atom.Object: true,
	atom.Embed: true, atom.Head: true,
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Key == key {
			return true
		}
	}
	return false
}

// furniture reports whether n is page furniture by its role or hiding.
func furniture(n *html.Node) bool {
	if hasAttr(n, "hidden") || attr(n, "aria-hidden") == "true" {
		return true
	}
	switch attr(n, "role") {
	case "navigation", "banner", "contentinfo", "complementary", "search", "dialog":
		return true
	}
	return false
}

// prune removes what is not content, and link-heavy blocks such as menus.
func prune(n *html.Node) {
	for c := n.FirstChild; c != nil; {
		next := c.NextSibling
		if c.Type == html.ElementNode && (dropped[c.DataAtom] && c.DataAtom != atom.Head || furniture(c) && c.DataAtom != atom.Body && c.DataAtom != atom.Html) {
			n.RemoveChild(c)
		} else if c.Type == html.CommentNode {
			n.RemoveChild(c)
		} else {
			prune(c)
			if c.Type == html.ElementNode && isMenu(c) {
				n.RemoveChild(c)
			}
		}
		c = next
	}
}

// isMenu is a list or block that is mostly links and short: a menu, a tag
// cloud, a "related" strip.
func isMenu(n *html.Node) bool {
	switch n.DataAtom {
	case atom.Ul, atom.Ol, atom.Div, atom.Section, atom.Table:
	default:
		return false
	}
	total, linked := textLen(n, false), textLen(n, true)
	return total > 0 && total < 600 && linked*10 > total*7
}

func textLen(n *html.Node, onlyLinks bool) int {
	var count func(n *html.Node, inLink bool) int
	count = func(n *html.Node, inLink bool) int {
		if n.Type == html.TextNode {
			if !onlyLinks || inLink {
				return len(strings.Fields(n.Data)) + len(strings.TrimSpace(n.Data))
			}
			return 0
		}
		if n.Type == html.ElementNode && n.DataAtom == atom.A {
			inLink = true
		}
		sum := 0
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			sum += count(c, inLink)
		}
		return sum
	}
	return count(n, false)
}

// pickRoot chooses the main content: an article or main element with real
// text in it, else the body.
func pickRoot(doc *html.Node) *html.Node {
	var body, article, main *html.Node
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch {
			case n.DataAtom == atom.Body && body == nil:
				body = n
			case n.DataAtom == atom.Main && main == nil:
				main = n
			case (n.DataAtom == atom.Article || attr(n, "role") == "main") && (article == nil || textLen(n, false) > textLen(article, false)):
				if n.DataAtom == atom.Article || main == nil {
					article = n
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	for _, c := range []*html.Node{main, article} {
		if c != nil && textLen(c, false) > 200 {
			return c
		}
	}
	if body != nil {
		return body
	}
	return doc
}

func pageTitle(doc *html.Node) string {
	var title, og string
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.DataAtom {
			case atom.Title:
				if title == "" && n.FirstChild != nil {
					title = n.FirstChild.Data
				}
			case atom.Meta:
				if attr(n, "property") == "og:title" && og == "" {
					og = attr(n, "content")
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if t := oneLine(og, 200); t != "" {
		return t
	}
	return oneLine(title, 200)
}

func firstHeading(n *html.Node) string {
	if n.Type == html.ElementNode && n.DataAtom == atom.H1 {
		return oneLine(plainText(n), 200)
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if h := firstHeading(c); h != "" {
			return h
		}
	}
	return ""
}

func plainText(n *html.Node) string {
	var b strings.Builder
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

// mdWriter writes markdown as it walks the tree. Blocks are separated by a
// blank line; inline text is collapsed to single spaces.
type mdWriter struct {
	base    *url.URL
	out     strings.Builder
	listDep int
	ordered []int // the next number of each open ordered list (0: bulleted)
	quote   int
	pre     bool
}

var blockTags = map[atom.Atom]bool{
	atom.P: true, atom.Div: true, atom.Section: true, atom.Article: true, atom.Main: true, atom.Figure: true,
	atom.Figcaption: true, atom.Details: true, atom.Summary: true, atom.Address: true, atom.Dl: true,
	atom.Dt: true, atom.Dd: true, atom.Hr: true, atom.Body: true,
}

func (w *mdWriter) String() string {
	lines := strings.Split(w.out.String(), "\n")
	var out []string
	blank := 0
	for _, l := range lines {
		l = strings.TrimRight(l, " \t")
		if l == "" {
			if blank++; blank > 1 {
				continue
			}
		} else {
			blank = 0
		}
		out = append(out, l)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// breakBlock ends the current block with a blank line.
func (w *mdWriter) breakBlock() {
	s := w.out.String()
	if s == "" || strings.HasSuffix(s, "\n\n") {
		return
	}
	if strings.HasSuffix(s, "\n") {
		w.out.WriteString("\n")
		return
	}
	w.out.WriteString("\n\n")
}

// startLine begins a new line (not a new block).
func (w *mdWriter) startLine() {
	s := w.out.String()
	if s != "" && !strings.HasSuffix(s, "\n") {
		w.out.WriteString("\n")
	}
}

func (w *mdWriter) prefix() string {
	return strings.Repeat("> ", w.quote)
}

func (w *mdWriter) text(s string) {
	if w.pre {
		w.out.WriteString(s)
		return
	}
	collapsed := strings.Join(strings.Fields(s), " ")
	if collapsed == "" {
		if s != "" && !strings.HasSuffix(w.out.String(), " ") && !strings.HasSuffix(w.out.String(), "\n") && w.out.Len() > 0 {
			w.out.WriteString(" ")
		}
		return
	}
	cur := w.out.String()
	if strings.HasSuffix(cur, " ") && strings.ContainsRune(".,;:!?)", rune(collapsed[0])) {
		// A space written after a link or emphasis, before the punctuation that follows it.
		cur = strings.TrimRight(cur, " ")
		w.out.Reset()
		w.out.WriteString(cur)
	}
	if cur == "" || strings.HasSuffix(cur, "\n") {
		w.out.WriteString(w.prefix())
	} else if (s[0] == ' ' || s[0] == '\n' || s[0] == '\t') && !strings.HasSuffix(cur, " ") {
		w.out.WriteString(" ")
	}
	w.out.WriteString(collapsed)
	if last := s[len(s)-1]; (last == ' ' || last == '\n' || last == '\t') && !strings.HasSuffix(w.out.String(), " ") {
		w.out.WriteString(" ")
	}
}

func (w *mdWriter) children(n *html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		w.node(c)
	}
}

func (w *mdWriter) link(href string) string {
	href = strings.TrimSpace(href)
	if href == "" || strings.HasPrefix(href, "#") || strings.HasPrefix(strings.ToLower(href), "javascript:") || strings.HasPrefix(strings.ToLower(href), "mailto:") {
		return ""
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	if w.base != nil {
		u = w.base.ResolveReference(u)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	u.Fragment = ""
	return u.String()
}

func (w *mdWriter) node(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		w.text(n.Data)
		return
	case html.ElementNode:
	default:
		w.children(n)
		return
	}
	switch n.DataAtom {
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		level := int(n.DataAtom.String()[1] - '0')
		t := oneLine(plainText(n), 300)
		if t == "" {
			return
		}
		w.breakBlock()
		w.out.WriteString(w.prefix() + strings.Repeat("#", level) + " " + t + "\n\n")
	case atom.Br:
		w.out.WriteString("\n")
	case atom.Hr:
		w.breakBlock()
	case atom.Pre:
		code := strings.Trim(plainText(n), "\n")
		if strings.TrimSpace(code) == "" {
			return
		}
		w.breakBlock()
		w.out.WriteString("```\n" + code + "\n```\n\n")
	case atom.Code, atom.Kbd, atom.Samp:
		t := oneLine(plainText(n), 300)
		if t != "" {
			w.text(" ")
			w.out.WriteString("`" + t + "`")
			w.out.WriteString(" ")
		}
	case atom.Strong, atom.B:
		w.wrap(n, "**")
	case atom.Em, atom.I:
		w.wrap(n, "*")
	case atom.A:
		t := oneLine(plainText(n), 300)
		href := w.link(attr(n, "href"))
		if t == "" {
			return
		}
		if href == "" {
			w.text(" " + t + " ")
			return
		}
		w.text(" ")
		w.out.WriteString("[" + t + "](" + href + ")")
		w.out.WriteString(" ")
	case atom.Img:
		// Pictures are not text.
	case atom.Ul, atom.Ol:
		if w.listDep > 0 {
			w.startLine() // a list inside an item stays with it
		} else {
			w.breakBlock()
		}
		w.listDep++
		if n.DataAtom == atom.Ol {
			w.ordered = append(w.ordered, 1)
		} else {
			w.ordered = append(w.ordered, 0)
		}
		w.children(n)
		w.ordered = w.ordered[:len(w.ordered)-1]
		w.listDep--
		if w.listDep == 0 {
			w.breakBlock()
		}
	case atom.Li:
		w.startLine()
		indent := strings.Repeat("  ", max(w.listDep-1, 0))
		marker := "- "
		if k := len(w.ordered) - 1; k >= 0 && w.ordered[k] > 0 {
			marker = strconv.Itoa(w.ordered[k]) + ". "
			w.ordered[k]++
		}
		w.out.WriteString(w.prefix() + indent + marker)
		w.children(n)
		w.startLine()
	case atom.Blockquote:
		w.breakBlock()
		w.quote++
		w.children(n)
		w.quote--
		w.breakBlock()
	case atom.Table:
		w.breakBlock()
		w.children(n)
		w.breakBlock()
	case atom.Tr:
		w.startLine()
		var cells []string
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && (c.DataAtom == atom.Td || c.DataAtom == atom.Th) {
				cells = append(cells, oneLine(plainText(c), 200))
			}
		}
		if len(strings.Join(cells, "")) > 0 {
			w.out.WriteString(w.prefix() + strings.Join(cells, " | ") + "\n")
		}
	case atom.Thead, atom.Tbody, atom.Tfoot:
		w.children(n)
	default:
		if blockTags[n.DataAtom] {
			w.breakBlock()
			w.children(n)
			w.breakBlock()
			return
		}
		w.children(n)
	}
}

func (w *mdWriter) wrap(n *html.Node, mark string) {
	t := oneLine(plainText(n), 300)
	if t == "" {
		return
	}
	w.text(" ")
	w.out.WriteString(mark + t + mark + " ")
}
