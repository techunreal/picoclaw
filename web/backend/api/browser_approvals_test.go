package api

import (
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

func TestPersistBrowserDomain_AddsOnce(t *testing.T) {
	configPath := setupChatAttachmentTestEnv(t)
	h := NewHandler(configPath)

	if err := h.persistBrowserDomain("https://News.Example/path"); err != nil {
		t.Fatalf("persistBrowserDomain() error = %v", err)
	}
	if err := h.persistBrowserDomain("news.example"); err != nil {
		t.Fatalf("persistBrowserDomain() second error = %v", err)
	}

	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	count := 0
	for _, domain := range cfg.Tools.Browser.AllowedDomains {
		if domain == "news.example" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("domains = %v, want one news.example", cfg.Tools.Browser.AllowedDomains)
	}
}

// Only a website that this answer always allowed goes into the list.
func TestKeepWebsite(t *testing.T) {
	configPath := setupChatAttachmentTestEnv(t)
	h := NewHandler(configPath)
	answer := func(decision, first, kind, host string) string {
		return `{"decision":"` + decision + `","first":` + first + `,"question":{"kind":"` + kind +
			`","fields":[{"name":"website","value":"` + host + `"}]}}`
	}
	for _, body := range []string{
		answer("always", "true", "websites", "kept.example"),
		answer("once", "true", "websites", "once.example"),
		answer("always", "false", "websites", "late.example"),
		answer("always", "true", "commands", "command.example"),
		`not json`,
	} {
		if err := h.keepWebsite([]byte(body)); err != nil {
			t.Errorf("%s: %v", body, err)
		}
	}
	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, domain := range cfg.Tools.Browser.AllowedDomains {
		if strings.HasSuffix(domain, ".example") {
			kept = append(kept, domain)
		}
	}
	if len(kept) != 1 || kept[0] != "kept.example" {
		t.Errorf("kept = %v", kept)
	}
}
