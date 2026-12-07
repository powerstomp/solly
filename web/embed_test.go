package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandlerServesEmbeddedSPA(t *testing.T) {
	h := Handler()

	// Root serves index.html with no-cache.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `<div id="app">`) {
		t.Fatalf("GET / unexpected body: %q", rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("GET / Cache-Control = %q, want no-cache", got)
	}

	// SPA route falls back to index.html.
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/transfers", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<div id="app">`) {
		t.Fatalf("GET /transfers failed: status=%d", rec.Code)
	}

	// Embedded favicon is served with no-cache.
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/favicon.svg", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<svg") {
		t.Fatalf("GET /favicon.svg failed: status=%d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("GET /favicon.svg Cache-Control = %q, want no-cache", got)
	}

	// Missing asset with extension returns 404 instead of index.html.
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/assets/does-not-exist.js", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET missing asset status = %d, want 404", rec.Code)
	}

	// /api/* never falls back to SPA HTML.
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/nope", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /api/v1/nope status = %d, want 404", rec.Code)
	}
}
