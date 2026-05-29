package api

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed openapi.json
var openapiSpec []byte

//go:embed swagger-ui
var swaggerUIFS embed.FS

func (s *Server) handleOpenAPISpec(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(openapiSpec)
}

// swaggerUIHandler serves the vendored Swagger UI assets under /docs/.
func swaggerUIHandler() http.Handler {
	sub, err := fs.Sub(swaggerUIFS, "swagger-ui")
	if err != nil {
		panic("api: embedded swagger-ui missing: " + err.Error())
	}
	return http.StripPrefix("/docs/", http.FileServerFS(sub))
}

func (s *Server) handleDocsRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/docs/", http.StatusMovedPermanently)
}
