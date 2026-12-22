package config

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/joho/godotenv"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"
)

type Config struct {
	DbURL              string
	DbURLRO            string
	Port               string
	Host               string
	BaseURL            string
	JWTIssuer          string
	JWTAudience        string
	JWTPrivateEncKey   string
	OAuthRedirectBase  string
	GoogleClientID     string
	GoogleClientSecret string
	GithubClientID     string
	GithubClientSecret string

	UIDev       bool
	Env         string
	Debug       bool
	Swagger     bool
	SwaggerHost string

	DBStudioEnabled bool
	DBStudioBind    string
	DBStudioPort    string
	DBStudioUser    string
	DBStudioPass    string

	// OpenBao and Wazuh are configured together or not at all. See
	// OpenBaoEnabled.
	OpenBaoAddr            string
	OpenBaoAppRoleMount    string
	OpenBaoRoleID          string
	OpenBaoSecretID        string
	OpenBaoWazuhSecretPath string
	WazuhManagerAddress    string
	WazuhManagerPort       string
	WazuhAgentVersion      string
	WazuhAgentSHA256       string
}

// OpenBaoEnabled reports whether OpenBao is configured. validateConfig rejects
// a partial configuration, so one field is enough to tell.
func (c Config) OpenBaoEnabled() bool { return c.OpenBaoAddr != "" }

var (
	once    sync.Once
	cached  Config
	loadErr error
)

func Load() (Config, error) {
	once.Do(func() {
		_ = godotenv.Load()

		// Use a private viper to avoid global mutation/races
		v := viper.New()

		// Defaults
		v.SetDefault("bind.address", "127.0.0.1")
		v.SetDefault("bind.port", "8080")
		v.SetDefault("database.url", "postgres://user:pass@localhost:5432/db?sslmode=disable")
		v.SetDefault("database.url_ro", "")
		v.SetDefault("db_studio.enabled", false)
		v.SetDefault("db_studio.bind", "127.0.0.1")
		v.SetDefault("db_studio.port", "0") // 0 = random
		v.SetDefault("db_studio.user", "")
		v.SetDefault("db_studio.pass", "")
		v.SetDefault("base.url", "")

		v.SetDefault("openbao.approle_mount", "approle")

		v.SetDefault("ui.dev", false)
		v.SetDefault("env", "development")
		v.SetDefault("debug", false)
		v.SetDefault("swagger", false)
		v.SetDefault("swagger.host", "localhost:8080")

		// Env setup and binding
		v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
		v.AutomaticEnv()

		keys := []string{
			"bind.address",
			"bind.port",
			"base.url",
			"database.url",
			"database.url_ro",
			"jwt.issuer",
			"jwt.audience",
			"jwt.private.enc.key",
			"oauth.redirect.base",
			"google.client.id",
			"google.client.secret",
			"github.client.id",
			"github.client.secret",
			"ui.dev",
			"env",
			"debug",
			"swagger",
			"swagger.host",
			"db_studio.enabled",
			"db_studio.bind",
			"db_studio.port",
			"db_studio.user",
			"db_studio.pass",
			"openbao.addr",
			"openbao.approle_mount",
			"openbao.role_id",
			"openbao.secret_id",
			"openbao.wazuh_secret_path",
			"wazuh.manager_address",
			"wazuh.manager_port",
			"wazuh.agent_version",
			"wazuh.agent_sha256",
		}
		for _, k := range keys {
			_ = v.BindEnv(k)
		}

		// Build config
		cfg := Config{
			DbURL:              v.GetString("database.url"),
			DbURLRO:            v.GetString("database.url_ro"),
			Port:               v.GetString("bind.port"),
			Host:               v.GetString("bind.address"),
			BaseURL:            v.GetString("base.url"),
			JWTIssuer:          v.GetString("jwt.issuer"),
			JWTAudience:        v.GetString("jwt.audience"),
			JWTPrivateEncKey:   v.GetString("jwt.private.enc.key"),
			OAuthRedirectBase:  v.GetString("oauth.redirect.base"),
			GoogleClientID:     v.GetString("google.client.id"),
			GoogleClientSecret: v.GetString("google.client.secret"),
			GithubClientID:     v.GetString("github.client.id"),
			GithubClientSecret: v.GetString("github.client.secret"),

			UIDev:       v.GetBool("ui.dev"),
			Env:         v.GetString("env"),
			Debug:       v.GetBool("debug"),
			Swagger:     v.GetBool("swagger"),
			SwaggerHost: v.GetString("swagger.host"),

			DBStudioEnabled: v.GetBool("db_studio.enabled"),
			DBStudioBind:    v.GetString("db_studio.bind"),
			DBStudioPort:    v.GetString("db_studio.port"),
			DBStudioUser:    v.GetString("db_studio.user"),
			DBStudioPass:    v.GetString("db_studio.pass"),

			OpenBaoAddr:            strings.TrimSpace(v.GetString("openbao.addr")),
			OpenBaoAppRoleMount:    v.GetString("openbao.approle_mount"),
			OpenBaoRoleID:          strings.TrimSpace(v.GetString("openbao.role_id")),
			OpenBaoSecretID:        strings.TrimSpace(v.GetString("openbao.secret_id")),
			OpenBaoWazuhSecretPath: strings.TrimSpace(v.GetString("openbao.wazuh_secret_path")),
			WazuhManagerAddress:    strings.TrimSpace(v.GetString("wazuh.manager_address")),
			WazuhManagerPort:       strings.TrimSpace(v.GetString("wazuh.manager_port")),
			WazuhAgentVersion:      strings.TrimSpace(v.GetString("wazuh.agent_version")),
			WazuhAgentSHA256:       strings.ToLower(strings.TrimSpace(v.GetString("wazuh.agent_sha256"))),
		}

		// Validate
		if err := validateConfig(cfg); err != nil {
			loadErr = err
			return
		}

		cached = cfg
	})
	return cached, loadErr
}

func validateConfig(cfg Config) error {
	var errs []string

	// Required general settings
	req := map[string]string{
		"jwt.issuer":          cfg.JWTIssuer,
		"jwt.audience":        cfg.JWTAudience,
		"jwt.private.enc.key": cfg.JWTPrivateEncKey,
		"oauth.redirect.base": cfg.OAuthRedirectBase,
	}
	for k, v := range req {
		if strings.TrimSpace(v) == "" {
			errs = append(errs, fmt.Sprintf("missing required config key %q (env %s)", k, envNameFromKey(k)))
		}
	}

	// OAuth provider requirements:
	googleOK := strings.TrimSpace(cfg.GoogleClientID) != "" && strings.TrimSpace(cfg.GoogleClientSecret) != ""
	githubOK := strings.TrimSpace(cfg.GithubClientID) != "" && strings.TrimSpace(cfg.GithubClientSecret) != ""

	// If partially configured, report what's missing for each
	if !googleOK && (cfg.GoogleClientID != "" || cfg.GoogleClientSecret != "") {
		if cfg.GoogleClientID == "" {
			errs = append(errs, fmt.Sprintf("google.client.id is missing (env %s) while google.client.secret is set", envNameFromKey("google.client.id")))
		}
		if cfg.GoogleClientSecret == "" {
			errs = append(errs, fmt.Sprintf("google.client.secret is missing (env %s) while google.client.id is set", envNameFromKey("google.client.secret")))
		}
	}
	if !githubOK && (cfg.GithubClientID != "" || cfg.GithubClientSecret != "") {
		if cfg.GithubClientID == "" {
			errs = append(errs, fmt.Sprintf("github.client.id is missing (env %s) while github.client.secret is set", envNameFromKey("github.client.id")))
		}
		if cfg.GithubClientSecret == "" {
			errs = append(errs, fmt.Sprintf("github.client.secret is missing (env %s) while github.client.id is set", envNameFromKey("github.client.secret")))
		}
	}

	// Enforce minimum: at least one full provider
	if !googleOK && !githubOK {
		errs = append(errs, "at least one OAuth provider must be fully configured: either Google (google.client.id + google.client.secret) or GitHub (github.client.id + github.client.secret)")
	}

	errs = append(errs, validateOpenBao(cfg)...)

	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

var (
	agentVersionRe = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	sha256Re       = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// validateOpenBao requires all of the OpenBao and Wazuh settings or none of
// them, and refuses to send the credentials in clear text.
func validateOpenBao(cfg Config) []string {
	var set, missing []string
	for _, f := range []struct{ key, value string }{
		{"openbao.addr", cfg.OpenBaoAddr},
		{"openbao.role_id", cfg.OpenBaoRoleID},
		{"openbao.secret_id", cfg.OpenBaoSecretID},
		{"openbao.wazuh_secret_path", cfg.OpenBaoWazuhSecretPath},
		{"wazuh.manager_address", cfg.WazuhManagerAddress},
		{"wazuh.manager_port", cfg.WazuhManagerPort},
		{"wazuh.agent_version", cfg.WazuhAgentVersion},
		{"wazuh.agent_sha256", cfg.WazuhAgentSHA256},
	} {
		if f.value == "" {
			missing = append(missing, envNameFromKey(f.key))
		} else {
			set = append(set, f.key)
		}
	}
	if len(set) == 0 {
		return nil
	}
	var errs []string
	if len(missing) > 0 {
		errs = append(errs, "openbao and wazuh settings must be set together; missing env "+strings.Join(missing, ", "))
	}
	if cfg.WazuhAgentVersion != "" && !agentVersionRe.MatchString(cfg.WazuhAgentVersion) {
		errs = append(errs, "wazuh.agent_version must look like 1.2.3")
	}
	if cfg.WazuhAgentSHA256 != "" && !sha256Re.MatchString(cfg.WazuhAgentSHA256) {
		errs = append(errs, "wazuh.agent_sha256 must be 64 hex characters")
	}
	if cfg.OpenBaoAddr != "" {
		u, err := url.Parse(cfg.OpenBaoAddr)
		local := err == nil && u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")
		if err != nil || u.Host == "" || (u.Scheme != "https" && !local) {
			errs = append(errs, "openbao.addr must be an https URL (http is allowed for localhost only)")
		}
	}
	return errs
}

func envNameFromKey(key string) string {
	return strings.ToUpper(strings.ReplaceAll(key, ".", "_"))
}

func DebugPrintConfig() {
	cfg, _ := Load()
	b, err := yaml.Marshal(cfg)
	if err != nil {
		fmt.Println("error marshalling config:", err)
		return
	}
	fmt.Println("Loaded configuration:")
	fmt.Println(string(b))
}

func IsUIDev() bool {
	cfg, _ := Load()
	return cfg.UIDev
}

func IsDev() bool {
	cfg, _ := Load()
	return strings.EqualFold(cfg.Env, "development")
}

func IsDebug() bool {
	cfg, _ := Load()
	return cfg.Debug
}

func IsSwaggerEnabled() bool {
	cfg, _ := Load()
	return cfg.Swagger
}
