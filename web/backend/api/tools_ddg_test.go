package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

func TestWebSearchConfigDuckDuckGoWaitSettings(t *testing.T) {
	configPath, cleanup := setupOAuthTestEnv(t)
	defer cleanup()
	mux := http.NewServeMux()
	NewHandler(configPath).RegisterRoutes(mux)

	type waits struct {
		MinInterval int `json:"min_interval_seconds"`
		MaxWait     int `json:"max_wait_seconds"`
	}
	call := func(method, duckduckgo string) (int, waits) {
		t.Helper()
		body := `{"provider":"auto","settings":{"duckduckgo":` + duckduckgo + `}}`
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, "/api/tools/web-search-config", strings.NewReader(body)))
		var response struct {
			Settings map[string]waits `json:"settings"`
		}
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
		}
		return rec.Code, response.Settings["duckduckgo"]
	}

	if _, got := call(http.MethodGet, `{}`); got != (waits{8, 30}) {
		t.Errorf("defaults = %+v, want 8 and 30", got)
	}
	status, got := call(http.MethodPut,
		`{"enabled":true,"max_results":5,"min_interval_seconds":12,"max_wait_seconds":45}`)
	if status != http.StatusOK || got != (waits{12, 45}) {
		t.Errorf("update: status %d, %+v, want 12 and 45", status, got)
	}
	// A client that does not know these fields must not reset them.
	if _, got = call(http.MethodPut, `{"enabled":true,"max_results":5}`); got != (waits{12, 45}) {
		t.Errorf("after an update without the fields: %+v, want 12 and 45", got)
	}
	for _, invalid := range []string{
		`{"enabled":false,"min_interval_seconds":-1}`,
		`{"enabled":false,"min_interval_seconds":0}`,
		`{"enabled":false,"max_wait_seconds":121}`,
	} {
		if status, _ = call(http.MethodPut, invalid); status != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", invalid, status)
		}
	}
	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if ddg := cfg.Tools.Web.DuckDuckGo; !ddg.Enabled || ddg.MinIntervalSeconds != 12 || ddg.MaxWaitSeconds != 45 {
		t.Errorf("saved config = %+v, want enabled with 12 and 45", ddg)
	}
}
