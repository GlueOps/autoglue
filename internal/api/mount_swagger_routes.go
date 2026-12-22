package api

import (
	"net/http"

	"github.com/glueops/autoglue/docs"
	"github.com/go-chi/chi/v5"
)

// docsPath is the UI page that renders the API reference.
const docsPath = "/docs"

// mountSwaggerRoutes serves the OpenAPI spec. The reference itself is a page in
// the UI, with its renderer bundled: it sends requests with the user's session,
// so its code must not come from a CDN. The old addresses redirect there.
func mountSwaggerRoutes(r chi.Router) {
	toDocs := http.RedirectHandler(docsPath, http.StatusFound)
	r.Method(http.MethodGet, "/swagger", toDocs)
	r.Method(http.MethodGet, "/swagger/", toDocs)
	r.Method(http.MethodGet, "/swagger/index.html", toDocs)
	r.Get("/swagger/openapi.json", serveSwaggerFromEmbed(docs.SwaggerJSON, "application/json"))
	r.Get("/swagger/openapi.yaml", serveSwaggerFromEmbed(docs.SwaggerYAML, "application/x-yaml"))
}
