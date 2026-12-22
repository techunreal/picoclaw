package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestModelListShowsEffectiveStreaming(t *testing.T) {
	configPath, cleanup := setupOAuthTestEnv(t)
	defer cleanup()
	if err := os.WriteFile(configPath, []byte(`{"version":3,"model_list":[
		{"model_name":"unset","provider":"openai","model":"a"},
		{"model_name":"off","provider":"openai","model":"b","streaming":{"enabled":false}},
		{"model_name":"on","provider":"openai","model":"c","streaming":{"enabled":true}}
	]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	NewHandler(configPath).RegisterRoutes(mux)
	send := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
		}
		return rec
	}
	check := func(step string, want map[string]bool) {
		t.Helper()
		var list struct {
			Models []struct {
				ModelName string `json:"model_name"`
				Streaming *struct {
					Enabled *bool `json:"enabled"`
				} `json:"streaming"`
			} `json:"models"`
		}
		if err := json.Unmarshal(send(http.MethodGet, "/api/models", "").Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		seen := 0
		for _, model := range list.Models {
			enabled, ok := want[model.ModelName]
			if !ok {
				continue
			}
			seen++
			if model.Streaming == nil || model.Streaming.Enabled == nil {
				t.Errorf("%s: %s has no streaming state", step, model.ModelName)
			} else if *model.Streaming.Enabled != enabled {
				t.Errorf("%s: %s = %v, want %v", step, model.ModelName, *model.Streaming.Enabled, enabled)
			}
		}
		if seen != len(want) {
			t.Errorf("%s: %d models found, want %d", step, seen, len(want))
		}
	}

	check("loaded", map[string]bool{"unset": true, "off": false, "on": true})

	send(http.MethodPut, "/api/models/by-name/unset",
		`{"model_name":"unset","provider":"openai","model":"a","streaming":{"enabled":false},"api_keys":["k1","k2"]}`)
	check("switched off", map[string]bool{"unset": false, "unset__key_1": false})
	send(http.MethodPut, "/api/models/by-name/unset", `{"model_name":"unset","provider":"openai","model":"a2"}`)
	check("edited without the field", map[string]bool{"unset": false, "unset__key_1": false})
	send(http.MethodPut, "/api/models/by-name/unset",
		`{"model_name":"unset","provider":"openai","model":"a2","streaming":{"enabled":true}}`)
	check("switched on", map[string]bool{"unset": true})
	send(http.MethodPost, "/api/models",
		`{"model_name":"added","provider":"openai","model":"d","streaming":{"enabled":false}}`)
	check("added", map[string]bool{"added": false})
}
