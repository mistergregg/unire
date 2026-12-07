package egress

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// GuardedDialContext returns a dial function for Unire's own outbound requests
// to addresses an agent chose (a page it asked to read). It applies the same
// rule as a sandbox in "Internet only" mode: public addresses are allowed;
// private, loopback, link-local and similar ones are refused unless an entry of
// allow covers them. Like the proxy it resolves the name itself and connects to
// the address it checked, so a name cannot resolve to something else the second
// time, and every redirect hop goes through it again.
func GuardedDialContext(allow []Entry) func(ctx context.Context, network, addr string) (net.Conn, error) {
	pol := Policy{Mode: ModeInternet, Entries: allow}
	dialer := net.Dialer{Timeout: 15 * time.Second}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, portStr, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("bad address %q", addr)
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("bad port in %q", addr)
		}
		host = strings.Trim(host, "[]")
		dest := net.JoinHostPort(host, portStr)
		var ips []net.IP
		if ip := net.ParseIP(host); ip != nil {
			ips = []net.IP{ip}
		} else {
			found, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(found) == 0 {
				return nil, fmt.Errorf("cannot resolve %s", host)
			}
			for _, f := range found {
				ips = append(ips, f.IP)
			}
		}
		var lastErr error
		reason := ""
		tried := false
		for _, ip := range ips {
			ok, why := pol.decide(host, ip, port)
			if !ok {
				reason = why
				continue
			}
			tried = true
			conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), portStr))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		if !tried {
			return nil, &BlockedError{Dest: dest, Reason: reason}
		}
		return nil, lastErr
	}
}
