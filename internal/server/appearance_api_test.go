package server

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestAppearance(t *testing.T) {
	e := newEnv(t)

	// Requires login.
	if code, _ := e.do("GET", "/api/appearance", nil); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET = %d, want 401", code)
	}

	e.setup()

	// Defaults before saving.
	code, body := e.do("GET", "/api/appearance", nil)
	if code != http.StatusOK {
		t.Fatalf("GET = %d %s", code, body)
	}
	var got Appearance
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got.Theme != "system" || got.Scheme != "slate" || got.Customized {
		t.Fatalf("default = %+v, want system/slate customized=false", got)
	}

	// Reject invalid values.
	if code, _ := e.do("PUT", "/api/appearance", map[string]string{"theme": "neon", "scheme": "slate"}); code != http.StatusBadRequest {
		t.Fatalf("invalid theme = %d, want 400", code)
	}
	if code, _ := e.do("PUT", "/api/appearance", map[string]string{"theme": "dark", "scheme": "bogus"}); code != http.StatusBadRequest {
		t.Fatalf("invalid scheme = %d, want 400", code)
	}

	// Save valid values and survive restart.
	code, body = e.do("PUT", "/api/appearance", map[string]string{"theme": "dark", "scheme": "rose"})
	if code != http.StatusOK {
		t.Fatalf("PUT = %d %s", code, body)
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got.Theme != "dark" || got.Scheme != "rose" || !got.Customized {
		t.Fatalf("saved = %+v, want dark/rose customized=true", got)
	}

	e.restart()
	if code, body = e.do("POST", "/api/login", map[string]string{"password": goodPassword}); code != http.StatusOK {
		t.Fatalf("login after restart = %d %s", code, body)
	}
	code, body = e.do("GET", "/api/appearance", nil)
	if code != http.StatusOK {
		t.Fatalf("GET after restart = %d %s", code, body)
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got.Theme != "dark" || got.Scheme != "rose" || !got.Customized {
		t.Fatalf("after restart = %+v, want dark/rose customized=true", got)
	}
}
