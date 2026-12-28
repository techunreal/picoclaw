package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

func TestSummarizePercentOfAModel(t *testing.T) {
	configPath, cleanup := setupOAuthTestEnv(t)
	defer cleanup()
	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ModelList = []*config.ModelConfig{{
		ModelName: "m", Provider: "openai", Model: "gpt-x", APIKeys: config.SimpleSecureStrings("k"),
	}}
	if err = config.SaveConfig(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	NewHandler(configPath).RegisterRoutes(mux)

	for _, step := range []struct {
		field string
		want  int
	}{
		{`, "summarize_token_percent": 40`, 40},
		{``, 40}, // a page that does not know the setting keeps it
		{`, "summarize_token_percent": 0`, 0},
	} {
		body := `{"model_name": "m", "provider": "openai", "model": "gpt-x"` + step.field + `}`
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/models/by-name/m", strings.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("PUT: %d %s", rec.Code, rec.Body)
		}
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/models", nil))
		var list struct{ Models []modelResponse }
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		if got := list.Models[0].SummarizePercent; got != step.want {
			t.Errorf("after %q: %d, want %d", step.field, got, step.want)
		}
	}
}
