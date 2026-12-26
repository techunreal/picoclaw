package integrationtools

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/providers"
	toolshared "github.com/sipeed/picoclaw/pkg/tools/shared"
)

type nativeModel struct {
	providers.LLMProvider
	supported bool
	search    func(ctx context.Context, search providers.NativeSearch) (*providers.NativeSearchResult, error)
	asked     []providers.NativeSearch
}

func (m *nativeModel) SupportsNativeSearch() bool { return m.supported }

func (m *nativeModel) NativeSearch(ctx context.Context, search providers.NativeSearch) (*providers.NativeSearchResult, error) {
	m.asked = append(m.asked, search)
	return m.search(ctx, search)
}

type otherEngine struct{ calls int }

func (e *otherEngine) Search(context.Context, string, int, string) (string, error) {
	e.calls++
	return "OTHER ENGINE", nil
}

func found(context.Context, providers.NativeSearch) (*providers.NativeSearchResult, error) {
	result := &providers.NativeSearchResult{Text: "It rains."}
	for _, name := range []string{"a", "b", "c"} {
		result.Sources = append(result.Sources, providers.NativeSearchSource{Title: "Page\n" + name, URL: "https://" + name + ".test"})
	}
	return result, nil
}

func searchTool(prefer bool, engine *otherEngine) *WebSearchTool {
	return &WebSearchTool{
		preferNative: prefer, maxOutputChars: 12000, provider: engine,
		candidateResolver: func(string) []searchCandidate {
			return []searchCandidate{{name: "other", provider: engine, maxResults: 5}}
		},
	}
}

func TestNativeSearchComesFirst(t *testing.T) {
	model, engine := &nativeModel{supported: true, search: found}, &otherEngine{}
	ctx := toolshared.WithToolModel(t.Context(), model, "gpt-5")
	result := searchTool(true, engine).Execute(ctx, map[string]any{"query": " rain ", "count": 2.0, "range": "w"})
	want := "Results for: rain (via the model's provider)\nIt rains.\n1. Page a\n   https://a.test\n2. Page b\n   https://b.test"
	if result.IsError || result.ForLLM != want || result.ForUser != want {
		t.Errorf("result = %q", result.ForLLM)
	}
	if engine.calls != 0 || !slices.Equal(model.asked, []providers.NativeSearch{{Model: "gpt-5", Query: "rain", Period: "w"}}) {
		t.Errorf("asked %+v, other engine %d times", model.asked, engine.calls)
	}
}

func TestOtherEngineAfterNativeSearch(t *testing.T) {
	fails := func(context.Context, providers.NativeSearch) (*providers.NativeSearchResult, error) {
		return nil, errors.New("not allowed")
	}
	nothing := func(context.Context, providers.NativeSearch) (*providers.NativeSearchResult, error) {
		return &providers.NativeSearchResult{}, nil
	}
	for name, test := range map[string]struct {
		prefer bool
		model  *nativeModel
		asked  int
	}{
		"error":         {true, &nativeModel{supported: true, search: fails}, 1},
		"no result":     {true, &nativeModel{supported: true, search: nothing}, 1},
		"not supported": {true, &nativeModel{search: found}, 0},
		"switched off":  {false, &nativeModel{supported: true, search: found}, 0},
	} {
		engine := &otherEngine{}
		result := searchTool(test.prefer, engine).Execute(toolshared.WithToolModel(t.Context(), test.model, "m"), map[string]any{"query": "rain"})
		if result.ForLLM != "OTHER ENGINE" || engine.calls != 1 || len(test.model.asked) != test.asked {
			t.Errorf("%s: %q, native asked %d times", name, result.ForLLM, len(test.model.asked))
		}
	}
}

// A user who stops the turn must not cause another search.
func TestStoppedNativeSearchEndsTheTool(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	model := &nativeModel{supported: true, search: func(ctx context.Context, _ providers.NativeSearch) (*providers.NativeSearchResult, error) {
		cancel()
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	engine := &otherEngine{}
	result := searchTool(true, engine).Execute(toolshared.WithToolModel(ctx, model, "m"), map[string]any{"query": "rain"})
	if !result.IsError || !strings.Contains(result.ForLLM, "canceled") || engine.calls != 0 {
		t.Errorf("result = %q, other engine %d times", result.ForLLM, engine.calls)
	}
}

func TestToolWithoutOtherEngines(t *testing.T) {
	if tool, err := NewWebSearchTool(WebSearchToolOptions{}); tool != nil || err != nil {
		t.Errorf("nothing is set up, but there is a tool: %v, %v", tool, err)
	}
	tool, err := NewWebSearchTool(WebSearchToolOptions{PreferNative: true})
	if err != nil || tool == nil || !tool.OnlyNative() {
		t.Fatalf("tool = %+v, %v", tool, err)
	}
	if other, _ := NewWebSearchTool(WebSearchToolOptions{PreferNative: true, DuckDuckGoEnabled: true}); other.OnlyNative() {
		t.Error("DuckDuckGo is set up")
	}
	model := &nativeModel{supported: true, search: found}
	if result := tool.Execute(toolshared.WithToolModel(t.Context(), model, "m"), map[string]any{"query": "rain"}); result.IsError {
		t.Errorf("result = %q", result.ForLLM)
	}
	if result := tool.Execute(t.Context(), map[string]any{"query": "rain"}); !result.IsError {
		t.Errorf("result without a model = %q", result.ForLLM)
	}
}
