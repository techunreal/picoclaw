package config

import (
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func TestExpandMultiKeyModels_SingleKey(t *testing.T) {
	models := []*ModelConfig{
		{
			ModelName: "gpt-4",
			Model:     "openai/gpt-4o",
			APIKeys:   SimpleSecureStrings("single-key"),
		},
	}

	result := expandMultiKeyModels(models)

	if len(result) != 1 {
		t.Fatalf("expected 1 model, got %d", len(result))
	}

	if result[0].ModelName != "gpt-4" {
		t.Errorf("expected model_name 'gpt-4', got %q", result[0].ModelName)
	}

	if result[0].APIKey() != "single-key" {
		t.Errorf("expected api_key 'single-key', got %q", result[0].APIKey())
	}

	if len(result[0].Fallbacks) != 0 {
		t.Errorf("expected no fallbacks, got %v", result[0].Fallbacks)
	}
}

func TestExpandMultiKeyModels_APIKeysOnly(t *testing.T) {
	models := []*ModelConfig{
		{
			ModelName: "glm-4.7",
			Model:     "zhipu/glm-4.7",
			APIBase:   "https://api.example.com",
			APIKeys:   SimpleSecureStrings("key1", "key2", "key3"),
		},
	}

	result := expandMultiKeyModels(models)

	// Should expand to 3 models
	if len(result) != 3 {
		t.Fatalf("expected 3 models, got %d", len(result))
	}

	// First entry should be the primary with key1 and fallbacks
	primary := result[2] // Primary is added last
	if primary.ModelName != "glm-4.7" {
		t.Errorf("expected primary model_name 'glm-4.7', got %q", primary.ModelName)
	}
	if primary.APIKey() != "key1" {
		t.Errorf("expected primary api_key 'key1', got %q", primary.APIKey())
	}
	if len(primary.Fallbacks) != 2 {
		t.Errorf("expected 2 fallbacks, got %d", len(primary.Fallbacks))
	}
	if primary.Fallbacks[0] != "glm-4.7__key_1" {
		t.Errorf("expected first fallback 'glm-4.7__key_1', got %q", primary.Fallbacks[0])
	}
	if primary.Fallbacks[1] != "glm-4.7__key_2" {
		t.Errorf("expected second fallback 'glm-4.7__key_2', got %q", primary.Fallbacks[1])
	}

	// Second entry should be key2
	second := result[0]
	if second.ModelName != "glm-4.7__key_1" {
		t.Errorf("expected second model_name 'glm-4.7__key_1', got %q", second.ModelName)
	}
	if second.APIKey() != "key2" {
		t.Errorf("expected second api_key 'key2', got %q", second.APIKey())
	}

	// Third entry should be key3
	third := result[1]
	if third.ModelName != "glm-4.7__key_2" {
		t.Errorf("expected third model_name 'glm-4.7__key_2', got %q", third.ModelName)
	}
	if third.APIKey() != "key3" {
		t.Errorf("expected third api_key 'key3', got %q", third.APIKey())
	}
}

func TestExpandMultiKeyModels_APIKeyAndAPIKeys(t *testing.T) {
	models := []*ModelConfig{
		{
			ModelName: "gpt-4",
			Model:     "openai/gpt-4o",
			APIKeys:   SimpleSecureStrings("key0", "key1", "key2"),
		},
	}

	result := expandMultiKeyModels(models)

	// Should expand to 3 models (key0 from APIKey + key1, key2 from APIKeys)
	if len(result) != 3 {
		t.Fatalf("expected 3 models, got %d", len(result))
	}

	// Primary should use key0
	primary := result[2]
	if primary.APIKey() != "key0" {
		t.Errorf("expected primary api_key 'key0', got %q", primary.APIKey())
	}
	if len(primary.Fallbacks) != 2 {
		t.Errorf("expected 2 fallbacks, got %d", len(primary.Fallbacks))
	}
}

func TestExpandMultiKeyModels_WithExistingFallbacks(t *testing.T) {
	modelCfg := &ModelConfig{
		ModelName: "gpt-4",
		Model:     "openai/gpt-4o",
	}
	modelCfg.APIKeys = SimpleSecureStrings("key0", "key1") // Use internal field for multi-key testing
	modelCfg.Fallbacks = []string{"claude-3"}
	models := []*ModelConfig{modelCfg}

	result := expandMultiKeyModels(models)

	primary := result[1]
	// With 2 keys, we get 1 key fallback + 1 existing fallback = 2 total
	if len(primary.Fallbacks) != 2 {
		t.Fatalf("expected 2 fallbacks, got %d: %v", len(primary.Fallbacks), primary.Fallbacks)
	}

	// Key fallbacks should come first, then existing fallbacks
	if primary.Fallbacks[0] != "gpt-4__key_1" {
		t.Errorf("expected first fallback 'gpt-4__key_1', got %q", primary.Fallbacks[0])
	}
	if primary.Fallbacks[1] != "claude-3" {
		t.Errorf("expected second fallback 'claude-3', got %q", primary.Fallbacks[1])
	}
}

func TestExpandMultiKeyModels_EmptyAPIKeys(t *testing.T) {
	models := []*ModelConfig{
		{
			ModelName: "gpt-4",
			Model:     "openai/gpt-4o",
			APIKeys:   SimpleSecureStrings(),
		},
	}

	result := expandMultiKeyModels(models)

	// Should keep as-is with no changes
	if len(result) != 1 {
		t.Fatalf("expected 1 model, got %d", len(result))
	}

	if result[0].ModelName != "gpt-4" {
		t.Errorf("expected model_name 'gpt-4', got %q", result[0].ModelName)
	}
}

func TestExpandMultiKeyModels_Deduplication(t *testing.T) {
	models := []*ModelConfig{
		{
			ModelName: "gpt-4",
			Model:     "openai/gpt-4o",
			APIKeys:   SimpleSecureStrings("key1", "key2", "key1"), // Duplicate key1
		},
	}

	result := expandMultiKeyModels(models)

	t.Logf("result: %#v", result)
	// Should only create 2 models (deduplicated keys)
	if len(result) != 2 {
		t.Fatalf("expected 2 models (deduplicated), got %d", len(result))
	}

	primary := result[1]
	if primary.APIKey() != "key1" {
		t.Errorf("expected primary api_key 'key1', got %q", primary.APIKey())
	}
	if len(primary.Fallbacks) != 1 {
		t.Errorf("expected 1 fallback, got %d", len(primary.Fallbacks))
	}
}

func TestExpandMultiKeyModels_PreservesOtherFields(t *testing.T) {
	modelCfg := &ModelConfig{
		ModelName:           "gpt-4",
		Provider:            "openrouter",
		Model:               "openai/gpt-4o",
		APIBase:             "https://api.example.com",
		Proxy:               "http://proxy:8080",
		RPM:                 60,
		MaxTokensField:      "max_completion_tokens",
		RequestTimeout:      30,
		ThinkingLevel:       "high",
		ToolSchemaTransform: "simple",
		Streaming:           NewModelStreamingConfig(true),
	}
	modelCfg.APIKeys = SimpleSecureStrings("key0", "key1") // Use internal field for multi-key testing
	models := []*ModelConfig{modelCfg}

	result := expandMultiKeyModels(models)

	// Check primary entry preserves all fields
	primary := result[1]
	if primary.APIBase != "https://api.example.com" {
		t.Errorf("expected api_base preserved, got %q", primary.APIBase)
	}
	if primary.Provider != "openrouter" {
		t.Errorf("expected provider preserved, got %q", primary.Provider)
	}
	if primary.Proxy != "http://proxy:8080" {
		t.Errorf("expected proxy preserved, got %q", primary.Proxy)
	}
	if primary.RPM != 60 {
		t.Errorf("expected rpm preserved, got %d", primary.RPM)
	}
	if primary.MaxTokensField != "max_completion_tokens" {
		t.Errorf("expected max_tokens_field preserved, got %q", primary.MaxTokensField)
	}
	if primary.RequestTimeout != 30 {
		t.Errorf("expected request_timeout preserved, got %d", primary.RequestTimeout)
	}
	if primary.ThinkingLevel != "high" {
		t.Errorf("expected thinking_level preserved, got %q", primary.ThinkingLevel)
	}
	if primary.ToolSchemaTransform != "simple" {
		t.Errorf("expected tool_schema_transform preserved, got %q", primary.ToolSchemaTransform)
	}
	if !primary.Streaming.IsEnabled() {
		t.Error("expected streaming config preserved on primary")
	}

	// Check additional entry also preserves fields
	additional := result[0]
	if additional.Provider != "openrouter" {
		t.Errorf("expected additional provider preserved, got %q", additional.Provider)
	}
	if additional.APIBase != "https://api.example.com" {
		t.Errorf("expected additional api_base preserved, got %q", additional.APIBase)
	}
	if additional.RPM != 60 {
		t.Errorf("expected additional rpm preserved, got %d", additional.RPM)
	}
	if additional.ToolSchemaTransform != "simple" {
		t.Errorf("expected additional tool_schema_transform preserved, got %q", additional.ToolSchemaTransform)
	}
	if !additional.Streaming.IsEnabled() {
		t.Error("expected streaming config preserved on additional")
	}
}

func TestExpandMultiKeyModels_IsVirtualFlag(t *testing.T) {
	models := []*ModelConfig{
		{
			ModelName: "gpt-4",
			Model:     "openai/gpt-4o",
			APIKeys:   SimpleSecureStrings("key1", "key2", "key3"),
		},
	}

	result := expandMultiKeyModels(models)

	// Should expand to 3 models
	if len(result) != 3 {
		t.Fatalf("expected 3 models, got %d", len(result))
	}

	// Primary model should NOT be virtual
	primary := result[2]
	if primary.isVirtual {
		t.Errorf("primary model should not be virtual")
	}
	if primary.ModelName != "gpt-4" {
		t.Errorf("expected primary model_name 'gpt-4', got %q", primary.ModelName)
	}

	// Virtual models should have isVirtual = true
	virtual1 := result[0]
	if !virtual1.isVirtual {
		t.Errorf("gpt-4__key_1 should be virtual")
	}
	if virtual1.ModelName != "gpt-4__key_1" {
		t.Errorf("expected virtual model_name 'gpt-4__key_1', got %q", virtual1.ModelName)
	}

	virtual2 := result[1]
	if !virtual2.isVirtual {
		t.Errorf("gpt-4__key_2 should be virtual")
	}
	if virtual2.ModelName != "gpt-4__key_2" {
		t.Errorf("expected virtual model_name 'gpt-4__key_2', got %q", virtual2.ModelName)
	}

	// IsVirtual() method should work
	if !virtual1.IsVirtual() {
		t.Errorf("IsVirtual() should return true for virtual model")
	}
	if primary.IsVirtual() {
		t.Errorf("IsVirtual() should return false for primary model")
	}
}

func TestExpandMultiKeyModels_SingleKey_NotVirtual(t *testing.T) {
	models := []*ModelConfig{
		{
			ModelName: "gpt-4",
			Model:     "openai/gpt-4o",
			APIKeys:   SimpleSecureStrings("single-key"),
		},
	}

	result := expandMultiKeyModels(models)

	if len(result) != 1 {
		t.Fatalf("expected 1 model, got %d", len(result))
	}

	// Single key model should NOT be virtual
	if result[0].isVirtual {
		t.Errorf("single key model should not be virtual")
	}
}

func TestExpandMultiKeyModels_PrimaryKeepsAllKeys(t *testing.T) {
	models := []*ModelConfig{
		{
			ModelName: "multi",
			Model:     "openai/gpt-4o",
			APIKeys:   SimpleSecureStrings("key1", "key2", "key3"),
		},
	}

	result := expandMultiKeyModels(models)
	if len(result) != 3 {
		t.Fatalf("expected 3 models, got %d", len(result))
	}

	primary := result[len(result)-1]
	if len(primary.APIKeys) != 3 {
		t.Fatalf("primary APIKeys = %v, want all 3 keys for round-trip saves", primary.APIKeys.Values())
	}
	if primary.APIKey() != "key1" {
		t.Fatalf("primary APIKey() = %q, want key1", primary.APIKey())
	}
}

func TestMultiKeyConfig_RoundTripPreservesAllKeys(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")

	cfg := DefaultConfig()
	cfg.ModelList = []*ModelConfig{
		{
			ModelName: "multi",
			Provider:  "openai",
			Model:     "gpt-4o-mini",
			APIKeys:   SimpleSecureStrings("key1", "key2"),
		},
	}
	cfg.Agents.Defaults.ModelName = "multi"
	if err := SaveConfig(configPath, cfg); err != nil {
		t.Fatalf("SaveConfig error: %v", err)
	}

	loaded, err := LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig error: %v", err)
	}
	var primary *ModelConfig
	for _, model := range loaded.ModelList {
		if model.ModelName == "multi" {
			primary = model
			break
		}
	}
	if primary == nil {
		t.Fatal("primary model missing after load")
	}
	if keys := primary.APIKeys.Values(); len(keys) != 2 || keys[0] != "key1" || keys[1] != "key2" {
		t.Fatalf("api_keys = %v, want [key1 key2]", keys)
	}

	// Saving the expanded config must not drop the second key.
	if err := SaveConfig(configPath, loaded); err != nil {
		t.Fatalf("second SaveConfig error: %v", err)
	}
	reloaded, err := LoadConfig(configPath)
	if err != nil {
		t.Fatalf("second LoadConfig error: %v", err)
	}
	for _, model := range reloaded.ModelList {
		if model.ModelName == "multi" {
			if keys := model.APIKeys.Values(); len(keys) != 2 {
				t.Fatalf("after round-trip api_keys = %v, want 2 keys", keys)
			}
			return
		}
	}
	t.Fatal("primary model missing after second load")
}

func TestMergeAPIKeys(t *testing.T) {
	tests := []struct {
		name     string
		apiKey   string
		apiKeys  []string
		expected []string
	}{
		{
			name:     "both empty",
			apiKey:   "",
			apiKeys:  nil,
			expected: nil,
		},
		{
			name:     "only ApiKey",
			apiKey:   "key1",
			apiKeys:  nil,
			expected: []string{"key1"},
		},
		{
			name:     "only ApiKeys",
			apiKey:   "",
			apiKeys:  []string{"key1", "key2"},
			expected: []string{"key1", "key2"},
		},
		{
			name:     "both with overlap",
			apiKey:   "key1",
			apiKeys:  []string{"key1", "key2", "key3"},
			expected: []string{"key1", "key2", "key3"},
		},
		{
			name:     "with whitespace",
			apiKey:   "  key1  ",
			apiKeys:  []string{"  key2  ", "  key1  "},
			expected: []string{"key1", "key2"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := mergeAPIKeys(tt.apiKey, tt.apiKeys)
			if len(result) != len(tt.expected) {
				t.Fatalf("expected %d keys, got %d", len(tt.expected), len(result))
			}
			for i, k := range result {
				if k != tt.expected[i] {
					t.Errorf("expected key[%d] = %q, got %q", i, tt.expected[i], k)
				}
			}
		})
	}
}

// Every setting of a model must also count when it has several API keys. The fields are read
// by reflection, so a field that is added later is covered as well.
func TestExpandMultiKeyModels_CopiesEveryField(t *testing.T) {
	model := &ModelConfig{}
	fields := reflect.ValueOf(model).Elem()
	for i := range fields.NumField() {
		name, field := fields.Type().Field(i).Name, fields.Field(i)
		switch {
		case !field.CanSet(): // isVirtual, see below
		case name == "Streaming":
			model.Streaming = NewModelStreamingConfig(false)
		case name == "APIKeys":
			model.APIKeys = SimpleSecureStrings("key0", "key1", "key2")
		case field.Kind() == reflect.String:
			field.SetString("text of " + name)
		case field.Kind() == reflect.Int:
			field.SetInt(int64(i + 1))
		case field.Kind() == reflect.Float64:
			field.SetFloat(float64(i) + 0.5)
		case field.Kind() == reflect.Bool:
			field.SetBool(true)
		case field.Type() == reflect.TypeFor[[]string]():
			field.Set(reflect.ValueOf([]string{"another model"}))
		case field.Type() == reflect.TypeFor[map[string]any]():
			field.Set(reflect.ValueOf(map[string]any{"key": "value"}))
		case field.Type() == reflect.TypeFor[map[string]string]():
			field.Set(reflect.ValueOf(map[string]string{"key": "value"}))
		default:
			t.Fatalf("this test does not know how to fill the field %s (%s)", name, field.Type())
		}
		if field.CanSet() && field.IsZero() {
			t.Fatalf("the field %s is empty, so the test would prove nothing", name)
		}
	}

	result := expandMultiKeyModels([]*ModelConfig{model})
	if len(result) != 3 {
		t.Fatalf("got %d models, want 3", len(result))
	}
	first, second, primary := result[0], result[1], result[2]
	for _, expanded := range result {
		got := reflect.ValueOf(expanded).Elem()
		for i := range got.NumField() {
			switch name := got.Type().Field(i).Name; name {
			case "ModelName", "Fallbacks", "APIKeys", "isVirtual":
			default:
				if !reflect.DeepEqual(got.Field(i).Interface(), fields.Field(i).Interface()) {
					t.Errorf("%s: %s = %v, want %v", expanded.ModelName, name, got.Field(i), fields.Field(i))
				}
			}
		}
	}

	name := model.ModelName
	for i, extra := range []*ModelConfig{first, second} {
		if want := fmt.Sprintf("%s__key_%d", name, i+1); extra.ModelName != want {
			t.Errorf("name of extra key %d = %q, want %q", i+1, extra.ModelName, want)
		}
		if keys := extra.APIKeys.Values(); !slices.Equal(keys, []string{fmt.Sprintf("key%d", i+1)}) {
			t.Errorf("%s has the keys %v", extra.ModelName, keys)
		}
		if len(extra.Fallbacks) != 0 {
			t.Errorf("%s has fallbacks of its own: %v", extra.ModelName, extra.Fallbacks)
		}
		if !extra.isVirtual {
			t.Errorf("%s is not virtual", extra.ModelName)
		}
	}
	if primary.ModelName != name || primary.isVirtual {
		t.Errorf("primary = %q, virtual %v", primary.ModelName, primary.isVirtual)
	}
	if keys := primary.APIKeys.Values(); !slices.Equal(keys, []string{"key0", "key1", "key2"}) {
		t.Errorf("primary has the keys %v", keys)
	}
	if want := []string{name + "__key_1", name + "__key_2", "another model"}; !slices.Equal(primary.Fallbacks, want) {
		t.Errorf("primary has the fallbacks %v, want %v", primary.Fallbacks, want)
	}
	if !slices.Equal(model.Fallbacks, []string{"another model"}) || len(model.APIKeys) != 3 {
		t.Error("the model itself was changed")
	}
}
