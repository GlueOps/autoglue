// Package openbao reads KV v2 secrets from OpenBao, authenticating with an
// AppRole.
package openbao

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	requestTimeout  = 30 * time.Second
	maxResponseBody = 1 << 20
)

type Config struct {
	// Addr is the server's base URL, e.g. https://vault.example.com.
	Addr string
	// AppRoleMount is the path the AppRole auth method is mounted at.
	AppRoleMount string
	RoleID       string
	SecretID     string
}

// Client logs in afresh for every read. Reads are rare (one per bootstrap or
// cluster action), so there is no token to cache, renew or lose track of. The
// secret_id must therefore not be limited to a number of uses.
type Client struct {
	cfg  Config
	http *http.Client
}

func New(cfg Config) *Client {
	cfg.Addr = strings.TrimRight(cfg.Addr, "/")
	cfg.AppRoleMount = strings.Trim(cfg.AppRoleMount, "/")
	return &Client{
		cfg: cfg,
		http: &http.Client{
			Timeout: requestTimeout,
			// net/http drops Authorization when a redirect changes host, but
			// not X-Vault-Token, so following one could hand the token away.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// ReadKV reads a KV v2 secret into out. path is the API path, including the
// mount and its data/ segment: secret/data/team/thing.
func (c *Client) ReadKV(ctx context.Context, path string, out any) error {
	token, err := c.login(ctx)
	if err != nil {
		return fmt.Errorf("openbao approle login: %w", err)
	}

	var res struct {
		Data struct {
			Data json.RawMessage `json:"data"`
		} `json:"data"`
	}
	path = strings.Trim(path, "/")
	if err := c.do(ctx, http.MethodGet, path, token, nil, &res); err != nil {
		return fmt.Errorf("openbao read %s: %w", path, err)
	}
	if len(res.Data.Data) == 0 || string(res.Data.Data) == "null" {
		return fmt.Errorf("openbao read %s: no data in response (is it a KV v2 path?)", path)
	}
	if err := json.Unmarshal(res.Data.Data, out); err != nil {
		// Not wrapped: a decode error can quote the secret's value.
		return fmt.Errorf("openbao read %s: secret does not have the expected fields", path)
	}
	return nil
}

func (c *Client) login(ctx context.Context) (string, error) {
	body, err := json.Marshal(map[string]string{
		"role_id":   c.cfg.RoleID,
		"secret_id": c.cfg.SecretID,
	})
	if err != nil {
		return "", err
	}
	var res struct {
		Auth struct {
			ClientToken string `json:"client_token"`
		} `json:"auth"`
	}
	if err := c.do(ctx, http.MethodPost, "auth/"+c.cfg.AppRoleMount+"/login", "", body, &res); err != nil {
		return "", err
	}
	if res.Auth.ClientToken == "" {
		return "", errors.New("no client token in response")
	}
	return res.Auth.ClientToken, nil
}

func (c *Client) do(ctx context.Context, method, path, token string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.Addr+"/v1/"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("X-Vault-Request", "true")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("X-Vault-Token", token)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Errors []string `json:"errors"`
		}
		_ = json.Unmarshal(raw, &e)
		if len(e.Errors) > 0 {
			return fmt.Errorf("%s: %s", resp.Status, strings.Join(e.Errors, "; "))
		}
		return errors.New(resp.Status)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return errors.New("response is not the expected JSON")
	}
	return nil
}
