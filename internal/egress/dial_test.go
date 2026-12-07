package egress

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGuardedDialRefusesPrivateAddressesUnlessAllowed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) }))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://") // 127.0.0.1:port

	_, err := GuardedDialContext(nil)(context.Background(), "tcp", addr)
	var blocked *BlockedError
	if !errors.As(err, &blocked) || !strings.Contains(blocked.Reason, "private") {
		t.Fatalf("loopback was not refused: %v", err)
	}
	for _, private := range []string{"10.1.2.3:80", "192.168.4.30:8080", "169.254.169.254:80", "[::1]:80", "172.16.0.5:443", "100.64.1.1:80"} {
		if _, err := GuardedDialContext(nil)(context.Background(), "tcp", private); !errors.As(err, &blocked) {
			t.Errorf("%s was not refused: %v", private, err)
		}
	}

	// An owner's allowed entry opens exactly what it names.
	host, port, _ := net.SplitHostPort(addr)
	_ = host
	p, _ := net.LookupPort("tcp", port)
	allow := []Entry{{IP: net.ParseIP("127.0.0.1"), Port: p}}
	conn, err := GuardedDialContext(allow)(context.Background(), "tcp", addr)
	if err != nil {
		t.Fatalf("an allowed address was refused: %v", err)
	}
	conn.Close()
	other := []Entry{{IP: net.ParseIP("127.0.0.1"), Port: p + 1}}
	if _, err := GuardedDialContext(other)(context.Background(), "tcp", addr); !errors.As(err, &blocked) {
		t.Errorf("an entry for another port opened this one: %v", err)
	}
}

func TestAnHTTPClientWithTheGuardRefusesPrivateTargets(t *testing.T) {
	inner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("secret")) }))
	defer inner.Close()
	client := &http.Client{Transport: &http.Transport{DialContext: GuardedDialContext(nil)}}
	// The client dials through the guard for every connection it makes, redirects included.
	if _, err := client.Get(inner.URL); err == nil || !strings.Contains(err.Error(), "private network address") {
		t.Errorf("direct = %v", err)
	}
}

func TestGuardedDialBadAddresses(t *testing.T) {
	for _, a := range []string{"nohost", "example.com:0", "example.com:99999", "example.com:x"} {
		if _, err := GuardedDialContext(nil)(context.Background(), "tcp", a); err == nil {
			t.Errorf("%q was accepted", a)
		}
	}
}
