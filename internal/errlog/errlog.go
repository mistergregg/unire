// Package errlog is where every error in Unire is reported to be kept. Reporting is
// one call from anywhere and never fails or blocks the caller; the server connects a
// sink that writes to the database. Text is cleaned of secrets and personal details
// before it goes anywhere, and an error that repeats is counted, not stored again.
package errlog

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"sync/atomic"
)

// Sources of errors.
const (
	SourceServer  = "server"  // a panic or failure inside Unire
	SourceHTTP    = "http"    // a request Unire answered with a 5xx
	SourceAgent   = "agent"   // a coding turn that failed
	SourceBrowser = "browser" // a script error in the web page
)

// Entry is one error as reported.
type Entry struct {
	Source  string
	Message string // what went wrong, one or two lines
	Detail  string // a stack trace or more context
	Where   string // the route, job, agent or page it came from
}

const (
	maxMessage = 500
	maxDetail  = 6000
	maxWhere   = 200
)

type sinkFn func(Entry, string)

var sink atomic.Pointer[sinkFn]

// SetSink sets where reports go (the fingerprint is passed along). nil turns it off.
func SetSink(f func(e Entry, fingerprint string)) {
	if f == nil {
		sink.Store(nil)
		return
	}
	s := sinkFn(f)
	sink.Store(&s)
}

// Report cleans and records an error. It is safe to call from anywhere, including
// from code that is already failing: a problem while recording is dropped.
func Report(e Entry) {
	defer func() { _ = recover() }()
	p := sink.Load()
	if p == nil {
		return
	}
	e.Message = cut(Redact(strings.TrimSpace(e.Message)), maxMessage)
	e.Detail = cut(Redact(e.Detail), maxDetail)
	e.Where = cut(Redact(e.Where), maxWhere)
	if e.Message == "" {
		return
	}
	(*p)(e, Fingerprint(e))
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

var (
	reHex    = regexp.MustCompile(`\b[0-9a-fA-F]{8,}\b`)
	reNumber = regexp.MustCompile(`\b\d{5,}\b`)
	reAddr   = regexp.MustCompile(`0x[0-9a-fA-F]+`)
)

// Fingerprint groups errors that are the same problem: the source and where it came
// from, plus the message with ids, addresses and long numbers taken out.
func Fingerprint(e Entry) string {
	m := reAddr.ReplaceAllString(e.Message, "0x?")
	m = reHex.ReplaceAllString(m, "<id>")
	m = reNumber.ReplaceAllString(m, "<n>")
	sum := sha256.Sum256([]byte(e.Source + "\x00" + e.Where + "\x00" + m))
	return hex.EncodeToString(sum[:8])
}

var redactions = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`(?i)\b(bearer|basic|token)\s+[A-Za-z0-9._~+/=-]{8,}`), "$1 [secret]"},
	{regexp.MustCompile(`(?i)([a-z0-9_.-]*(?:token|secret|password|passwd|pwd|api[_-]?key|apikey|authorization|cookie|credential)[a-z0-9_.-]*["']?\s*[=:]\s*)("[^"]*"|'[^']*'|\S+)`), "$1[secret]"},
	{regexp.MustCompile(`\b(?:gh[pousr]_|github_pat_|glpat-|xox[abprs]-|sk-|AKIA|AIza)[A-Za-z0-9_-]{8,}`), "[secret]"},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]*`), "[secret]"},
	{regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)[^/\s:@]+(?::[^/\s@]*)?@`), "$1[secret]@"},
	{regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`), "[email]"},
	{regexp.MustCompile(`\b[A-Za-z0-9+/_-]{40,}={0,2}`), "[secret]"},
	{regexp.MustCompile(`/(?:home|Users)/[^/\s]+`), "/home/~"},
	{regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`), "[ip]"},
}

// Redact removes what should never be stored: tokens, passwords, keys, URL logins,
// email addresses, IP addresses and the name in a home folder path.
func Redact(s string) string {
	for _, r := range redactions {
		s = r.re.ReplaceAllString(s, r.with)
	}
	return s
}
