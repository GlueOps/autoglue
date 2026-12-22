package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestSwaggerRoutes(t *testing.T) {
	r := chi.NewRouter()
	r.Use(SecurityHeaders)
	mountSwaggerRoutes(r)

	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}

	for _, path := range []string{"/swagger", "/swagger/", "/swagger/index.html"} {
		if w := get(path); w.Code != http.StatusFound || w.Header().Get("Location") != "/docs" {
			t.Errorf("GET %s = %d to %q, want a redirect to /docs", path, w.Code, w.Header().Get("Location"))
		}
	}
	for _, path := range []string{"/swagger/openapi.json", "/swagger/openapi.yaml"} {
		if w := get(path); w.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", path, w.Code)
		}
	}
}

// The docs page runs with the user's session, so scripts may only come from us.
func TestCSPAllowsNoThirdPartyScripts(t *testing.T) {
	w := httptest.NewRecorder()
	SecurityHeaders(http.NotFoundHandler()).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))

	for _, directive := range strings.Split(w.Header().Get("Content-Security-Policy"), "; ") {
		if name, sources, _ := strings.Cut(directive, " "); name == "script-src" {
			if strings.Contains(sources, "https:") {
				t.Errorf("script-src allows a third party: %s", sources)
			}
			return
		}
	}
	t.Error("no script-src directive")
}
