package openbao

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testPath = "secret/data/team/thing"

// fakeBao accepts role/s3cret on a non-default mount and serves secret, with
// status, to the token it issued.
func fakeBao(t *testing.T, status int, secret string) *Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/auth/ci/login", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in["role_id"] != "role" || in["secret_id"] != "s3cret" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errors":["invalid role or secret ID"]}`))
			return
		}
		_, _ = w.Write([]byte(`{"auth":{"client_token":"tok"}}`))
	})
	mux.HandleFunc("GET /v1/"+testPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Vault-Token") != "tok" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(secret))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return New(Config{Addr: srv.URL + "/", AppRoleMount: "ci", RoleID: "role", SecretID: "s3cret"})
}

func TestReadKV(t *testing.T) {
	c := fakeBao(t, 200, `{"data":{"data":{"token":"abc"},"metadata":{"version":3}}}`)
	var out struct{ Token string }
	if err := c.ReadKV(context.Background(), testPath, &out); err != nil {
		t.Fatal(err)
	}
	if out.Token != "abc" {
		t.Fatalf("token = %q", out.Token)
	}
}

func TestReadKVErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		status       int
		body, secret string
		want         string
	}{
		"bad credentials": {200, `{}`, "wrong", "invalid role or secret ID"},
		"denied":          {403, `{"errors":["permission denied"]}`, "s3cret", "permission denied"},
		"deleted version": {200, `{"data":{"data":null}}`, "s3cret", "no data"},
		"kv v1 shape":     {200, `{"data":{"token":"abc"}}`, "s3cret", "no data"},
	} {
		t.Run(name, func(t *testing.T) {
			c := fakeBao(t, tc.status, tc.body)
			c.cfg.SecretID = tc.secret
			err := c.ReadKV(context.Background(), testPath, &struct{}{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestReadKVErrorOmitsSecret(t *testing.T) {
	c := fakeBao(t, 200, `{"data":{"data":{"port":"hunter2"}}}`)
	var out struct{ Port json.Number }
	err := c.ReadKV(context.Background(), testPath, &out)
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("err = %v, want an error without the value", err)
	}
}

func TestTokenIsNotSentAcrossRedirect(t *testing.T) {
	hit := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_, _ = w.Write([]byte(`{"auth":{"client_token":"tok"}}`))
			return
		}
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	err := New(Config{Addr: srv.URL, AppRoleMount: "approle"}).ReadKV(context.Background(), testPath, &struct{}{})
	if err == nil || hit {
		t.Fatalf("err = %v, redirect followed = %v", err, hit)
	}
}
