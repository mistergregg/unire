package workflow

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mistergregg/unire/internal/agent"
)

func TestDefaultOllamaModel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"models":[{"name":"qwen:1"},{"name":"llama:2"}]}`))
	}))
	defer srv.Close()
	m, err := defaultOllamaModel(context.Background(), agent.EndpointConfig{URL: srv.URL})
	if err != nil || m != "qwen:1" {
		t.Fatalf("got %q, %v", m, err)
	}
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"models":[]}`))
	}))
	defer empty.Close()
	if _, err := defaultOllamaModel(context.Background(), agent.EndpointConfig{URL: empty.URL}); err == nil || !strings.Contains(err.Error(), "no model") {
		t.Fatalf("want no-model error, got %v", err)
	}
}
