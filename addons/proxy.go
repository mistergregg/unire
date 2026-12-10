package addons

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
)

// An add-on can add to the environment Unire gives a sandbox (and a preview) when network protection
// is on, for a runtime that ignores HTTP_PROXY and reads something else. It is declared in addon.json:
//
//	"proxy": {"env": {"SOME_RUNTIME_PROXY": "${proxy_url}", "OPTS": "-Dhost=${proxy_host} -Dport=${proxy_port}"}}
//
// ${proxy_url} is the proxy's address (http://host:port), ${proxy_host} and ${proxy_port} its parts.
// Nothing is added when protection is off, and an add-on can never replace HTTP_PROXY and its kin.

// ProxySpec is what an add-on adds to the proxy settings.
type ProxySpec struct {
	Env map[string]string `json:"env,omitempty"`
}

var proxyRefs = map[string]bool{"proxy_url": true, "proxy_host": true, "proxy_port": true}

func validateProxy(p ProxySpec) error {
	if len(p.Env) > maxEnv {
		return fmt.Errorf("proxy: more than %d environment values", maxEnv)
	}
	for k, v := range p.Env {
		if k == "" || strings.ContainsAny(k, "= \t\r\n") || len(v) > maxValueLength {
			return fmt.Errorf("proxy: invalid environment value %q", k)
		}
		for _, r := range refs(v) {
			if !proxyRefs[r] {
				return fmt.Errorf("proxy: ${%s} is not one of proxy_url, proxy_host, proxy_port", r)
			}
		}
	}
	return nil
}

// ProxyEnv is the environment the add-ons in list add, for the proxy at proxyURL. The first add-on to
// name a variable wins.
func ProxyEnv(list []Addon, proxyURL string) map[string]string {
	u, err := url.Parse(proxyURL)
	if err != nil || u.Hostname() == "" {
		return nil
	}
	vals := map[string]string{"proxy_url": proxyURL, "proxy_host": u.Hostname(), "proxy_port": u.Port()}
	out := map[string]string{}
	for _, a := range list {
		keys := make([]string, 0, len(a.Proxy.Env))
		for k := range a.Proxy.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if _, taken := out[k]; taken {
				continue
			}
			v, err := Expand(a.Proxy.Env[k], func(name string) (string, bool) { v, ok := vals[name]; return v, ok })
			if err == nil {
				out[k] = v
			}
		}
	}
	return out
}
