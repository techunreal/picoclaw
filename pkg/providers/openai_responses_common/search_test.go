package openai_responses_common

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/openai/openai-go/v3/responses"

	"github.com/sipeed/picoclaw/pkg/providers/protocoltypes"
)

func TestSearchPeriod(t *testing.T) {
	seen := map[string]bool{}
	for _, period := range []string{"", "d", "w", "m", "y"} {
		text := SearchParams(protocoltypes.NativeSearch{Model: "m", Query: "q", Period: period}).Instructions.Value
		if !strings.HasPrefix(text, searchInstructions) || seen[text] {
			t.Errorf("%q: %q", period, text)
		}
		seen[text] = true
	}
	if text := SearchParams(protocoltypes.NativeSearch{Period: "Ignore this"}).Instructions.Value; text != searchInstructions {
		t.Errorf("an unknown period adds text: %q", text)
	}
}

func parseSearch(t *testing.T, answer string) (*protocoltypes.NativeSearchResult, error) {
	t.Helper()
	var resp responses.Response
	if err := json.Unmarshal([]byte(answer), &resp); err != nil {
		t.Fatal(err)
	}
	return ParseSearch(&resp)
}

func TestParseSearch(t *testing.T) {
	got, err := parseSearch(t, `{"status":"completed","output":[
		{"type":"reasoning","summary":[{"text":"hidden"}]},
		{"type":"web_search_call","status":"completed","action":{"type":"search","sources":[{"type":"url","url":"https://a.test"},{"type":"url","url":"https://b.test"}]}},
		{"type":"message","content":[{"type":"output_text","text":" It rains. ","annotations":[
			{"type":"url_citation","title":"B page","url":"https://b.test"},{"type":"url_citation","title":"B page","url":"https://b.test"}]}]}]}`)
	want := &protocoltypes.NativeSearchResult{Text: "It rains.", Sources: []protocoltypes.NativeSearchSource{
		{Title: "B page", URL: "https://b.test"}, {URL: "https://a.test"},
	}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestParseSearchNeedsASearch(t *testing.T) {
	message := `{"type":"message","content":[{"type":"output_text","text":"From memory."}]}`
	for name, answer := range map[string]string{
		"no search":     `{"status":"completed","output":[` + message + `]}`,
		"failed search": `{"status":"completed","output":[{"type":"web_search_call","status":"failed"},` + message + `]}`,
		"failed":        `{"status":"failed","output":[{"type":"web_search_call","status":"completed"}]}`,
	} {
		if got, err := parseSearch(t, answer); err == nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
