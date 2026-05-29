package api

import (
	"net/http"
	"strings"
	"testing"
)

func TestSwaggerUIServed(t *testing.T) {
	srv, _ := newTestServer(t)

	// Index page.
	w := do(t, srv, http.MethodGet, "/docs/", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /docs/: code = %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", ct)
	}
	if body := w.Body.String(); !strings.Contains(body, "swagger-ui") || !strings.Contains(body, "/openapi.json") {
		t.Errorf("index.html does not reference swagger-ui / the spec URL")
	}

	// Vendored asset.
	if w := do(t, srv, http.MethodGet, "/docs/swagger-ui.css", ""); w.Code != http.StatusOK {
		t.Errorf("GET /docs/swagger-ui.css: code = %d, want 200", w.Code)
	}
}

func TestDocsRedirect(t *testing.T) {
	srv, _ := newTestServer(t)
	w := do(t, srv, http.MethodGet, "/docs", "")
	if w.Code != http.StatusMovedPermanently {
		t.Fatalf("GET /docs: code = %d, want 301", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/docs/" {
		t.Errorf("Location = %q, want /docs/", loc)
	}
}
