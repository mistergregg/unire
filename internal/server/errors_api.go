package server

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mistergregg/unire/internal/errlog"
	"github.com/mistergregg/unire/internal/store"
)

// How long errors are kept after they last happened.
const keepErrorsFor = 30 * 24 * time.Hour

// connectErrorLog sends reported errors to the database.
func (s *Server) connectErrorLog() {
	st := s.store
	errlog.SetSink(func(e errlog.Entry, fp string) { _ = st.RecordError(e, fp) })
}

// recordErrors reports requests that ended in a server error, and a panic in a handler,
// without changing what the caller sees.
func (s *Server) recordErrors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w}
		defer func() {
			if p := recover(); p != nil {
				if p == http.ErrAbortHandler {
					panic(p)
				}
				errlog.Report(errlog.Entry{Source: errlog.SourceServer, Message: fmt.Sprintf("panic in a request: %v", p),
					Detail: string(debug.Stack()), Where: routeOf(r)})
				if !rec.wrote {
					writeErr(rec, http.StatusInternalServerError, "internal error")
				}
				return
			}
			if rec.status >= 500 {
				msg := fmt.Sprintf("%s answered %d", routeOf(r), rec.status)
				if body := strings.TrimSpace(rec.body.String()); body != "" {
					msg += ": " + body
				}
				errlog.Report(errlog.Entry{Source: errlog.SourceHTTP, Message: msg, Where: routeOf(r)})
			}
		}()
		next.ServeHTTP(rec, r)
	})
}

// routeOf names the route (its pattern, so it holds no ids), not the address asked for.
func routeOf(r *http.Request) string {
	if r.Pattern != "" {
		return r.Pattern
	}
	return r.Method + " (no route)"
}

// statusRecorder remembers the status and the start of the body, and still allows
// streaming and websocket upgrades.
type statusRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
	body   bytes.Buffer
}

func (r *statusRecorder) WriteHeader(code int) {
	if !r.wrote {
		r.status, r.wrote = code, true
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if !r.wrote {
		r.status, r.wrote = http.StatusOK, true
	}
	if r.status >= 500 && r.body.Len() < 300 {
		r.body.Write(b[:min(len(b), 300-r.body.Len())])
	}
	return r.ResponseWriter.Write(b)
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("hijacking is not supported")
	}
	r.status, r.wrote = http.StatusSwitchingProtocols, true
	return h.Hijack()
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// ---- API ----

func (s *Server) listErrors(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	rows, err := s.store.Errors(status)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not read the errors")
		return
	}
	n, _ := s.store.CountNewErrors()
	writeJSON(w, http.StatusOK, map[string]any{"errors": rows, "new": n})
}

func (s *Server) setErrorStatus(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var body struct {
		Status string `json:"status"`
	}
	if err != nil || !readJSON(w, r, &body) {
		if err != nil {
			writeErr(w, http.StatusBadRequest, "bad id")
		}
		return
	}
	switch err := s.store.SetErrorStatus(id, body.Status); err {
	case nil:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case store.ErrNoError:
		writeErr(w, http.StatusNotFound, "no such error")
	default:
		writeErr(w, http.StatusBadRequest, err.Error())
	}
}

func (s *Server) deleteError(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad id")
		return
	}
	if err := s.store.DeleteError(id); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not delete")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// Errors from the web page are limited, so a page stuck in a loop cannot fill the list.
var clientErrLimit = struct {
	sync.Mutex
	window time.Time
	n      int
}{}

var pageName = regexp.MustCompile(`^#?[a-z-]{0,20}`)

func (s *Server) clientError(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Message string `json:"message"`
		Source  string `json:"source"`
		Line    int    `json:"line"`
		Stack   string `json:"stack"`
		Page    string `json:"page"`
	}
	if !readJSON(w, r, &b) {
		return
	}
	clientErrLimit.Lock()
	now := time.Now()
	if now.Sub(clientErrLimit.window) > time.Minute {
		clientErrLimit.window, clientErrLimit.n = now, 0
	}
	clientErrLimit.n++
	over := clientErrLimit.n > 30
	clientErrLimit.Unlock()
	if !over && strings.TrimSpace(b.Message) != "" {
		// Only the name of the page is kept (not an id after it), and the script's own name.
		page := pageName.FindString(b.Page)
		if page == "" {
			page = "#"
		}
		src := b.Source
		if i := strings.IndexAny(src, "?#"); i >= 0 {
			src = src[:i]
		}
		if i := strings.LastIndex(src, "/"); i >= 0 {
			src = src[i+1:]
		}
		detail := b.Stack
		if src != "" {
			detail = fmt.Sprintf("%s:%d\n%s", src, b.Line, detail)
		}
		errlog.Report(errlog.Entry{Source: errlog.SourceBrowser, Message: b.Message, Detail: detail, Where: "page " + page + " " + src})
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
