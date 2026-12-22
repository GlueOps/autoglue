package config

import (
	"strings"
	"testing"
)

func TestValidateOpenBao(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*Config)
		ok   bool
	}{
		"complete":         {func(*Config) {}, true},
		"unset":            {func(c *Config) { *c = Config{} }, true},
		"local http":       {func(c *Config) { c.OpenBaoAddr = "http://127.0.0.1:8200" }, true},
		"remote http":      {func(c *Config) { c.OpenBaoAddr = "http://bao.example.com" }, false},
		"no scheme":        {func(c *Config) { c.OpenBaoAddr = "bao.example.com" }, false},
		"no address":       {func(c *Config) { c.OpenBaoAddr = "" }, false},
		"no secret id":     {func(c *Config) { c.OpenBaoSecretID = "" }, false},
		"no secret path":   {func(c *Config) { c.OpenBaoWazuhSecretPath = "" }, false},
		"no manager":       {func(c *Config) { c.WazuhManagerAddress = "" }, false},
		"no port":          {func(c *Config) { c.WazuhManagerPort = "" }, false},
		"no version":       {func(c *Config) { c.WazuhAgentVersion = "" }, false},
		"version is a URL": {func(c *Config) { c.WazuhAgentVersion = "../../1.2.3" }, false},
		"short checksum":   {func(c *Config) { c.WazuhAgentSHA256 = "abc" }, false},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := Config{
				OpenBaoAddr: "https://bao.example.com", OpenBaoRoleID: "r", OpenBaoSecretID: "s",
				OpenBaoWazuhSecretPath: "secret/data/x", WazuhManagerAddress: "siem.example.com",
				WazuhManagerPort: "1", WazuhAgentVersion: "1.2.3", WazuhAgentSHA256: strings.Repeat("a", 64),
			}
			tc.edit(&cfg)
			if errs := validateOpenBao(cfg); (len(errs) == 0) != tc.ok {
				t.Fatalf("errs = %v, want ok = %v", errs, tc.ok)
			}
		})
	}
}
