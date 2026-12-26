package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBrowserToolsConfig_UnknownDomainPolicy(t *testing.T) {
	tests := []struct {
		name   string
		cfg    BrowserToolsConfig
		expect string
	}{
		{name: "default", cfg: BrowserToolsConfig{}, expect: "ask"},
		{name: "explicit ask", cfg: BrowserToolsConfig{PermissionPolicy: "ask"}, expect: "ask"},
		{name: "allow", cfg: BrowserToolsConfig{PermissionPolicy: "allow"}, expect: "allow"},
		{name: "deny", cfg: BrowserToolsConfig{PermissionPolicy: "deny"}, expect: "deny"},
		{name: "legacy allow", cfg: BrowserToolsConfig{AllowAllDomains: true}, expect: "allow"},
		{name: "unknown value", cfg: BrowserToolsConfig{PermissionPolicy: "sometimes"}, expect: "ask"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.cfg.UnknownDomainPolicy(); got != test.expect {
				t.Fatalf("UnknownDomainPolicy() = %q, want %q", got, test.expect)
			}
		})
	}
}

// A new installation does not ask about websites. A config that exists keeps what it does.
func TestBrowserPolicyOfNewAndOldConfigs(t *testing.T) {
	dir := t.TempDir()
	load := func(content string) string {
		path := filepath.Join(dir, "config.json")
		if content == "" {
			path = filepath.Join(dir, "none.json")
		} else if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		return cfg.Tools.Browser.UnknownDomainPolicy()
	}
	for content, want := range map[string]string{
		"":              "allow",
		`{"version":3}`: "ask",
		`{"version":3,"tools":{"browser":{"enabled":true}}}`:                                        "ask",
		`{"version":3,"tools":{"browser":{"permission_policy":"ask"}}}`:                             "ask",
		`{"version":3,"tools":{"browser":{"permission_policy":"deny"}}}`:                            "deny",
		`{"version":3,"tools":{"browser":{"allow_all_domains":true}}}`:                              "allow",
		`{"version":3,"tools":{"browser":{"allow_all_domains":false,"permission_policy":"allow"}}}`: "allow",
	} {
		if got := load(content); got != want {
			t.Errorf("%s: policy = %q, want %q", content, got, want)
		}
	}
}
