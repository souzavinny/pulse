package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

var httpMethods = map[string]bool{
	"get": true, "post": true, "put": true, "delete": true,
	"patch": true, "head": true, "options": true, "trace": true,
}

func TestOpenAPISpecValidAndServed(t *testing.T) {
	var doc map[string]any
	if err := json.Unmarshal(openapiSpec, &doc); err != nil {
		t.Fatalf("openapi.json is not valid JSON: %v", err)
	}
	for _, key := range []string{"openapi", "info", "paths"} {
		if doc[key] == nil {
			t.Errorf("spec missing %q", key)
		}
	}

	srv, _ := newTestServer(t)
	w := do(t, srv, http.MethodGet, "/openapi.json", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /openapi.json: code = %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if !json.Valid(w.Body.Bytes()) {
		t.Errorf("served spec is not valid JSON")
	}
}

func TestOpenAPISpecMatchesRoutes(t *testing.T) {
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(openapiSpec, &doc); err != nil {
		t.Fatal(err)
	}

	documented := map[string]bool{}
	for path, item := range doc.Paths {
		for key := range item {
			if httpMethods[strings.ToLower(key)] {
				documented[strings.ToUpper(key)+" "+path] = true
			}
		}
	}

	srv, _ := newTestServer(t)
	registered := map[string]bool{}
	for _, rt := range srv.apiRoutes() {
		registered[rt.method+" "+rt.pattern] = true
	}

	for r := range registered {
		if !documented[r] {
			t.Errorf("route %q is registered but not documented in openapi.json", r)
		}
	}
	for d := range documented {
		if !registered[d] {
			t.Errorf("operation %q is documented but not a registered route", d)
		}
	}
}
