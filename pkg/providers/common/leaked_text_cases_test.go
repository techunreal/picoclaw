package common

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// The case table is shared with the web UI
// (web/frontend/scripts/leaked-text.test.mjs): both sides must show the same
// final text for the same provider output.
func TestLeakedTextSharedCases(t *testing.T) {
	raw, err := os.ReadFile("testdata/leaked_text_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name    string `json:"name"`
		Input   string `json:"input"`
		Content string `json:"content"`
		Calls   []struct {
			ID        string         `json:"id"`
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		} `json:"calls"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no shared cases")
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			response := &LLMResponse{Content: tc.Input, FinishReason: "stop"}
			NormalizeTextToolCalls(response)
			if response.Content != tc.Content {
				t.Errorf("content = %q, want %q", response.Content, tc.Content)
			}
			if len(response.ToolCalls) != len(tc.Calls) {
				t.Fatalf("calls = %#v, want %#v", response.ToolCalls, tc.Calls)
			}
			for i, want := range tc.Calls {
				got := response.ToolCalls[i]
				if got.ID != want.ID || got.Name != want.Name || !reflect.DeepEqual(got.Arguments, want.Arguments) {
					t.Errorf("call[%d] = %#v, want %#v", i, got, want)
				}
			}

			// The UI cleans stored content again, so cleaning must be stable.
			again := &LLMResponse{Content: response.Content}
			NormalizeTextToolCalls(again)
			if again.Content != response.Content || len(again.ToolCalls) != 0 {
				t.Errorf("second pass changed content to %q, calls %#v", again.Content, again.ToolCalls)
			}
		})
	}
}
