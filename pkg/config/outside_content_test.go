package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOutsideContentIsMarkedUnlessSwitchedOff(t *testing.T) {
	for text, want := range map[string]bool{
		`{}`: true, `{"tools":{}}`: true, `{"tools":{"mark_outside_content":null}}`: true,
		`{"tools":{"mark_outside_content":true}}`: true, `{"tools":{"mark_outside_content":false}}`: false,
	} {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.Tools.IsMarkOutsideContentEnabled(); got != want {
			t.Errorf("%s: %v", text, got)
		}
		if err := SaveConfig(path, cfg); err != nil {
			t.Fatal(err)
		}
		if cfg, err = LoadConfig(path); err != nil || cfg.Tools.IsMarkOutsideContentEnabled() != want {
			t.Errorf("%s: another value after saving, %v", text, err)
		}
	}
	data, _ := json.Marshal(DefaultConfig())
	if strings.Contains(string(data), "mark_outside_content") {
		t.Error("a new config has the field without a choice of the user")
	}
}
