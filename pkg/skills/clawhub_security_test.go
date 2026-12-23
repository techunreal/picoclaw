package skills

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const testSkillText = "---\nname: demo\ndescription: Demo\n---\n# Demo\n"

// moderatedRegistry answers metadata requests with the given status and body and
// counts the downloads.
func moderatedRegistry(t *testing.T, status int, meta string) (*ClawHubRegistry, *int) {
	t.Helper()
	zipData := createTestZip(t, map[string]string{"SKILL.md": testSkillText})
	downloads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/download" {
			downloads++
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(zipData)
			return
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, meta)
	}))
	t.Cleanup(srv.Close)
	return newTestRegistry(srv.URL, ""), &downloads
}

func TestClawHubChecksSkillBeforeDownload(t *testing.T) {
	const (
		clean      = `{"skill":{"slug":"demo"},"moderation":{"isMalwareBlocked":false,"isSuspicious":false}}`
		noFlags    = `{"skill":{"slug":"demo"},"moderation":null}`
		suspicious = `{"skill":{"slug":"demo"},"moderation":{"isSuspicious":true}}`
		malware    = `{"skill":{"slug":"demo"},"moderation":{"isMalwareBlocked":true}}`
	)
	everything := InstallPolicy{AllowSuspicious: true, AllowUnverified: true}
	for name, test := range map[string]struct {
		status int
		meta   string
		policy InstallPolicy
		reason InstallBlockReason
	}{
		"clean":                         {200, clean, InstallPolicy{}, ""},
		"no flags":                      {200, noFlags, InstallPolicy{}, ""},
		"suspicious":                    {200, suspicious, InstallPolicy{AllowUnverified: true}, InstallBlockedSuspicious},
		"suspicious, accepted":          {200, suspicious, InstallPolicy{AllowSuspicious: true}, ""},
		"malware can never be accepted": {200, malware, everything, InstallBlockedMalware},
		"request refused":               {403, "no", InstallPolicy{AllowSuspicious: true}, InstallBlockedUnverified},
		"request refused, accepted":     {403, "no", InstallPolicy{AllowUnverified: true}, ""},
		"answer is not JSON":            {200, "<html>", InstallPolicy{}, InstallBlockedUnverified},
		"answer is not about any skill": {200, `{}`, InstallPolicy{}, InstallBlockedUnverified},
	} {
		t.Run(name, func(t *testing.T) {
			registry, downloads := moderatedRegistry(t, test.status, test.meta)
			target := filepath.Join(t.TempDir(), "demo")
			result, err := registry.DownloadAndInstall(WithInstallPolicy(context.Background(), test.policy), "demo", "", target)
			if test.reason == "" {
				require.NoError(t, err)
				require.NotNil(t, result)
				require.FileExists(t, filepath.Join(target, "SKILL.md"))
				return
			}
			var blocked *InstallBlockedError
			if !errors.As(err, &blocked) || blocked.Reason != test.reason {
				t.Errorf("error = %v, want reason %s", err, test.reason)
			}
			if *downloads != 0 {
				t.Errorf("the skill was downloaded %d time(s) before the check", *downloads)
			}
			if _, err := os.Stat(target); !os.IsNotExist(err) {
				t.Error("files were written")
			}
		})
	}
}

// roundTripFunc plays the internet, so that real host names can be used.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestClawHubArchiveAddress(t *testing.T) {
	const good = "https://github.com/acme/skills/archive/abc.zip"
	zipData := createTestZip(t, map[string]string{"SKILL.md": testSkillText})
	for name, test := range map[string]struct {
		archive, redirect string
		ok                bool
	}{
		"github":                      {good, "", true},
		"codeload":                    {"https://codeload.github.com/acme/skills/zip/abc", "", true},
		"redirect to codeload":        {good, "https://codeload.github.com/acme/skills/zip/abc", true},
		"plain http":                  {"http://github.com/acme/skills/archive/abc.zip", "", false},
		"local service":               {"http://127.0.0.1:18790/x.zip", "", false},
		"another host":                {"https://example.com/x.zip", "", false},
		"looks like github":           {"https://github.com.example.com/x.zip", "", false},
		"github as user name":         {"https://github.com@example.com/x.zip", "", false},
		"credentials":                 {"https://user:pw@github.com/x.zip", "", false},
		"another port":                {"https://github.com:8443/x.zip", "", false},
		"another github host":         {"https://gist.github.com/x.zip", "", false},
		"redirect to a local service": {good, "http://127.0.0.1:18790/x.zip", false},
		"redirect to another host":    {good, "https://example.com/x.zip", false},
		"redirect to http":            {good, "http://codeload.github.com/x.zip", false},
	} {
		t.Run(name, func(t *testing.T) {
			var requested []string
			registry := newTestRegistry("https://hub.example", "hub-secret")
			registry.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				answer := httptest.NewRecorder()
				switch {
				case r.URL.Host == "hub.example" && strings.HasSuffix(r.URL.Path, "/download"):
					answer.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(answer).Encode(map[string]any{"archiveUrl": test.archive})
				case r.URL.Host == "hub.example":
					_, _ = io.WriteString(answer, `{"skill":{"slug":"demo"}}`)
				default:
					requested = append(requested, r.URL.String())
					if token := r.Header.Get("Authorization"); token != "" {
						t.Errorf("the ClawHub token was sent to %s", r.URL.Host)
					}
					if test.redirect != "" && len(requested) == 1 {
						http.Redirect(answer, r, test.redirect, http.StatusFound)
						break
					}
					answer.Header().Set("Content-Type", "application/zip")
					_, _ = answer.Write(zipData)
				}
				response := answer.Result()
				response.Request = r
				return response, nil
			})

			target := filepath.Join(t.TempDir(), "demo")
			_, err := registry.DownloadAndInstall(context.Background(), "demo", "", target)
			if test.ok {
				require.NoError(t, err)
				require.FileExists(t, filepath.Join(target, "SKILL.md"))
				return
			}
			if err == nil {
				t.Error("the address was accepted")
			}
			allowed := 0
			if test.redirect != "" {
				allowed = 1
			}
			if len(requested) > allowed {
				t.Errorf("requests were sent: %v", requested)
			}
		})
	}
}
