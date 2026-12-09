package server

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mistergregg/unire/addons"
	"github.com/mistergregg/unire/internal/safe"
)

// The gateway an add-on can have (addons/gateway.go): the sandbox asks the network
// proxy for http://unire-artifacts/<add-on id>/<path>, the proxy hands the request
// here, and it is fetched from <the add-on's address>/<path> with the saved login.
// The login stays on this side: the sandbox only ever sees the gateway address.

var gatewayClient = &http.Client{
	Transport: &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 90 * time.Second,
		MaxIdleConnsPerHost:   4,
	},
	// Redirects are followed, as a repository may send files to its storage. Go drops
	// the Authorization header when a redirect goes to another host.
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("too many redirects")
		}
		if req.URL.Scheme != "https" && req.URL.Scheme != "http" {
			return fmt.Errorf("redirect to %s", req.URL.Scheme)
		}
		return nil
	},
}

// requestHeaders are the headers of the sandbox's request that are passed on.
var requestHeaders = []string{"Accept", "User-Agent", "Range", "If-None-Match", "If-Modified-Since"}

// responseHeaders are the headers of the answer that are passed back.
var responseHeaders = []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified", "Cache-Control"}

// plainOK reports whether a login may be sent over http:// to host: only to a
// machine on the owner's own network (a private or loopback address, or a plain or
// .local/.lan/.internal name), never across the internet in the clear.
func plainOK(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate()
	}
	for _, suf := range []string{".local", ".lan", ".internal", ".home.arpa"} {
		if strings.HasSuffix(host, suf) {
			return true
		}
	}
	return !strings.Contains(host, ".")
}

// gatewayHandler answers the sandbox's requests for a gateway.
func (s *Server) gatewayHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer safe.Recover("add-on gateway", nil)
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Unire: the repository gateway only serves GET and HEAD", http.StatusMethodNotAllowed)
			return
		}
		id, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		var a addons.Addon
		for _, x := range s.enabledAddons() {
			if x.ID == id && x.Gateway != nil {
				a = x
			}
		}
		if a.ID == "" {
			http.Error(w, "Unire: no repository gateway for "+id, http.StatusNotFound)
			return
		}
		target, err := s.gatewayTarget(a, rest, r.URL.RawQuery)
		if err != nil {
			http.Error(w, "Unire: "+err.Error(), http.StatusBadGateway)
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), r.Method, target.String(), nil)
		if err != nil {
			http.Error(w, "Unire: bad address", http.StatusBadGateway)
			return
		}
		for _, h := range requestHeaders {
			if v := r.Header.Get(h); v != "" {
				req.Header.Set(h, v)
			}
		}
		g := a.Gateway
		user, pass := s.addonValueOf(a, g.User), s.addonValueOf(a, g.Password)
		if user != "" || pass != "" {
			req.SetBasicAuth(user, pass)
		}
		resp, err := gatewayClient.Do(req)
		if err != nil {
			// The error text can hold the address but never the login (it is in a header).
			http.Error(w, "Unire: could not reach the artifact repository: "+err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			http.Error(w, fmt.Sprintf("Unire: the artifact repository refused the login saved in the add-on's settings (%d)", resp.StatusCode), resp.StatusCode)
			return
		}
		for _, h := range responseHeaders {
			if v := resp.Header.Get(h); v != "" {
				w.Header().Set(h, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	})
}

// gatewayTarget is the real address for rest below the add-on's repository.
func (s *Server) gatewayTarget(a addons.Addon, rest, query string) (*url.URL, error) {
	base, err := url.Parse(s.addonValueOf(a, a.Gateway.URL))
	if err != nil || (base.Scheme != "https" && base.Scheme != "http") || base.Hostname() == "" {
		return nil, fmt.Errorf("the add-on has no valid repository address")
	}
	hasLogin := s.addonValueOf(a, a.Gateway.User) != "" || s.addonValueOf(a, a.Gateway.Password) != ""
	if hasLogin && base.Scheme == "http" && !plainOK(base.Hostname()) {
		return nil, fmt.Errorf("the repository address is http:// and not on your own network: the login would cross the internet unencrypted. Use https://")
	}
	for _, seg := range strings.Split(rest, "/") {
		if seg == ".." || seg == "." || strings.ContainsAny(seg, "\\\x00") {
			return nil, fmt.Errorf("bad path")
		}
	}
	t := *base
	t.User = nil
	t.Fragment = ""
	t.Path = strings.TrimRight(base.Path, "/") + "/" + rest
	t.RawPath = ""
	t.RawQuery = query
	return &t, nil
}
