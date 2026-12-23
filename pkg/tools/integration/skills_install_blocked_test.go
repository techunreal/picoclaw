package integrationtools

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/skills"
)

// suspiciousRegistry is a registry that only reports the flag after the install.
type suspiciousRegistry struct{ mockInstallRegistry }

func (m *suspiciousRegistry) DownloadAndInstall(
	ctx context.Context, slug, version, targetDir string,
) (*skills.InstallResult, error) {
	result, err := m.mockInstallRegistry.DownloadAndInstall(ctx, slug, version, targetDir)
	if result != nil {
		result.IsSuspicious = true
	}
	return result, err
}

// Nobody can approve a warning inside an agent turn, so the tool must refuse.
func TestInstallSkillToolRefusesFlaggedAndUncheckedSkills(t *testing.T) {
	downloads := 0
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/download"):
			downloads++
			http.NotFound(w, r)
		case strings.HasSuffix(r.URL.Path, "/unchecked"):
			w.WriteHeader(http.StatusForbidden)
		case strings.HasSuffix(r.URL.Path, "/flagged"):
			_, _ = io.WriteString(w, `{"skill":{"slug":"flagged"},"moderation":{"isSuspicious":true}}`)
		default:
			_, _ = io.WriteString(w, `{"skill":{"slug":"malware"},"moderation":{"isMalwareBlocked":true}}`)
		}
	}))
	defer hub.Close()

	for slug, test := range map[string]struct {
		registry skills.SkillRegistry
		want     string
	}{
		"unchecked": {skills.NewClawHubRegistry(skills.ClawHubConfig{BaseURL: hub.URL}), "could not be done"},
		"flagged":   {skills.NewClawHubRegistry(skills.ClawHubConfig{BaseURL: hub.URL}), "suspicious"},
		"malware":   {skills.NewClawHubRegistry(skills.ClawHubConfig{BaseURL: hub.URL}), "malicious"},
		"late":      {&suspiciousRegistry{}, "suspicious"},
	} {
		t.Run(slug, func(t *testing.T) {
			manager := skills.NewRegistryManager()
			manager.AddRegistry(test.registry)
			workspace := t.TempDir()
			previous := filepath.Join(workspace, "skills", slug, "SKILL.md")
			if err := os.MkdirAll(filepath.Dir(previous), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(previous, []byte("previous"), 0o600); err != nil {
				t.Fatal(err)
			}
			result := NewInstallSkillTool(manager, workspace).Execute(context.Background(),
				map[string]any{"slug": slug, "registry": test.registry.Name(), "force": true})
			if !result.IsError || !strings.Contains(result.ForLLM, test.want) {
				t.Errorf("result = %v %q", result.IsError, result.ForLLM)
			}
			if data, _ := os.ReadFile(previous); string(data) != "previous" {
				t.Errorf("the previous version is lost: %q", data)
			}
		})
	}
	if downloads != 0 {
		t.Errorf("%d download(s) before the check", downloads)
	}
}
