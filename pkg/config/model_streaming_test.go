package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// streamingSetting returns the stored setting as text: "unset", "true" or "false".
func streamingSetting(t *testing.T, model *ModelConfig) string {
	t.Helper()
	data, err := json.Marshal(model)
	if err != nil {
		t.Fatal(err)
	}
	var stored struct {
		Streaming *struct {
			Enabled *bool `json:"enabled"`
		} `json:"streaming"`
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	switch {
	case stored.Streaming == nil || stored.Streaming.Enabled == nil:
		return "unset"
	case *stored.Streaming.Enabled:
		return "true"
	default:
		return "false"
	}
}

func TestModelStreamingSettingSurvivesSaveAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	const source = `{"version":3,"model_list":[
		{"model_name":"unset","model":"openai/a"},
		{"model_name":"empty","model":"openai/a","streaming":{}},
		{"model_name":"on","model":"openai/a","streaming":{"enabled":true}},
		{"model_name":"off","model":"openai/a","streaming":{"enabled":false}},
		{"model_name":"off-keys","model":"openai/a","streaming":{"enabled":false}},
		{"model_name":"unset-keys","model":"openai/a"}
	]}`
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range cfg.ModelList {
		if strings.HasSuffix(model.ModelName, "-keys") {
			model.APIKeys = SimpleSecureStrings("key-1", "key-2", "key-3")
		}
	}

	// The second round loads models that were expanded from several keys.
	for round := 1; round <= 2; round++ {
		if err := SaveConfig(path, cfg); err != nil {
			t.Fatal(err)
		}
		if cfg, err = LoadConfig(path); err != nil {
			t.Fatal(err)
		}
		want := map[string]string{
			"unset": "unset", "empty": "unset", "on": "true", "off": "false",
			"off-keys": "false", "off-keys__key_1": "false", "off-keys__key_2": "false",
			"unset-keys": "unset", "unset-keys__key_1": "unset", "unset-keys__key_2": "unset",
		}
		for _, model := range cfg.ModelList {
			if got := streamingSetting(t, model); got != want[model.ModelName] {
				t.Errorf("round %d: %s = %s, want %s", round, model.ModelName, got, want[model.ModelName])
			}
			delete(want, model.ModelName)
		}
		if len(want) > 0 {
			t.Errorf("round %d: models missing: %v", round, want)
		}
	}
}
