package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/config"
)

// importBundleRequest fails the test instead of hanging when the import never returns.
func importBundleRequest(t *testing.T, mux http.Handler, zipBytes []byte) *httptest.ResponseRecorder {
	t.Helper()
	body, contentType := bundleMultipart(t, zipBytes)
	req := httptest.NewRequest(http.MethodPost, "/api/agents/import-bundle", body)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		mux.ServeHTTP(rec, req)
	}()
	select {
	case <-done:
		return rec
	case <-time.After(10 * time.Second):
		t.Fatal("import did not return")
		return nil
	}
}

func longIDBundle(t *testing.T, id string) []byte {
	t.Helper()
	source := t.TempDir()
	writeBundleTestFiles(t, source)
	zipPath := filepath.Join(t.TempDir(), "bundle.zip")
	if err := writeAgentBundle(zipPath, source, agentBundleManifest{
		Format: agentBundleFormat, FormatVersion: 1, AgentID: id, AgentName: "Long",
	}, config.AgentConfig{ID: id, Name: "Long"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Clone(data)
}

func TestImportAgentBundleLongIDs(t *testing.T) {
	for _, length := range []int{10, 54, 55, 56, 63, 64} {
		t.Run(fmt.Sprint(length), func(t *testing.T) {
			configPath, _ := bundleTestEnv(t)
			mux := agentsTestMux(t, configPath)
			id := strings.Repeat("a", length)
			zipBytes := longIDBundle(t, id)

			seen := map[string]bool{}
			for i := range 12 {
				rec := importBundleRequest(t, mux, zipBytes)
				if rec.Code != http.StatusOK {
					t.Fatalf("import %d: status %d, body %s", i, rec.Code, rec.Body.String())
				}
				var result struct{ Agent string }
				if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if i == 0 && result.Agent != id {
					t.Errorf("first import got ID %q, want the original", result.Agent)
				}
				if seen[result.Agent] || len(result.Agent) > 64 || !agentIDPattern.MatchString(result.Agent) {
					t.Fatalf("import %d: bad or repeated ID %q", i, result.Agent)
				}
				seen[result.Agent] = true
			}
		})
	}
}

func TestUniqueBundleAgentIDReportsFailure(t *testing.T) {
	// A NUL byte makes os.Stat fail with something other than "not found".
	if id, err := uniqueBundleAgentID(&config.Config{}, "bad\x00root", "alpha"); err == nil {
		t.Errorf("unreadable folder: got ID %q, want an error", id)
	}

	cfg := &config.Config{}
	cfg.Agents.List = append(cfg.Agents.List, config.AgentConfig{ID: "alpha"}, config.AgentConfig{ID: "alpha-imported"})
	for i := 2; i < maxBundleIDAttempts; i++ {
		cfg.Agents.List = append(cfg.Agents.List, config.AgentConfig{ID: fmt.Sprintf("alpha-imported-%d", i)})
	}
	if id, err := uniqueBundleAgentID(cfg, t.TempDir(), "alpha"); err == nil {
		t.Errorf("every ID taken: got ID %q, want an error", id)
	}
}
