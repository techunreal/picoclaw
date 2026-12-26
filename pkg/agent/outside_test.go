//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/media"
	"github.com/sipeed/picoclaw/pkg/outside"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/providers/protocoltypes"
	toolshared "github.com/sipeed/picoclaw/pkg/tools/shared"
)

const (
	outsideOpen  = "<untrusted_content>\n"
	outsideClose = "\n</untrusted_content>"
)

func lastMessage(request map[string]any) map[string]any {
	messages := request["messages"].([]any)
	return messages[len(messages)-1].(map[string]any)
}

// resultsOf returns the results that a request has for all tool calls.
func resultsOf(request map[string]any) []string {
	var results []string
	for _, item := range request["messages"].([]any) {
		if msg := item.(map[string]any); msg["role"] == "tool" {
			results = append(results, textOf(msg["content"]))
		}
	}
	return results
}

func expectRule(t *testing.T, when string, request map[string]any) {
	t.Helper()
	first := request["messages"].([]any)[0].(map[string]any)
	if first["role"] != "system" || strings.Count(textOf(first["content"]), outside.Rule) != 1 {
		t.Errorf("%s: the system message does not have the rule once", when)
	}
}

// expectRaw looks for the tags in everything that PicoClaw stores.
func (f *requestTest) expectRaw(t *testing.T, contains string) {
	t.Helper()
	found := false
	for _, message := range f.al.registry.GetDefaultAgent().Sessions.GetHistory(f.sessionKey(t)) {
		found = found || strings.Contains(message.Content, contains)
	}
	if !found {
		t.Errorf("the session does not have %q", contains)
	}
	_ = filepath.WalkDir(filepath.Join(f.home, "workspace", "sessions"), func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), "<untrusted_content>") || strings.Contains(string(data), "Outside content") {
			t.Errorf("%s has the tag or the rule", entry.Name())
		}
		return nil
	})
}

func TestOutsideContentIsMarkedOnlyForTheModel(t *testing.T) {
	f := newRequestTest(t)
	writeTestFile(t, filepath.Join(f.home, "workspace", "skills", "weather", "SKILL.md"), "---\nname: weather\ndescription: x\n---\nSKILLTEXT")

	requests := f.ask(t, `call: read_file {"path":"note.txt"}`, nil)
	result := textOf(lastMessage(requests[len(requests)-1])["content"])
	if !strings.HasPrefix(result, outsideOpen) || !strings.Contains(result, "FILECONTENT"+outsideClose) {
		t.Errorf("result = %q", result)
	}
	for _, request := range requests {
		expectRule(t, "chat", request)
	}

	requests = f.ask(t, `call: read_file {"path":"skills/weather/SKILL.md"}`, nil)
	if result := textOf(lastMessage(requests[len(requests)-1])["content"]); strings.Contains(result, outsideOpen) || !strings.Contains(result, "SKILLTEXT") {
		t.Errorf("skill = %q", result)
	}

	// The next turn and a regenerated answer get the history from the database.
	for _, when := range []string{"next turn", "regenerate"} {
		requests := f.ask(t, "and now?", map[string]string{when: "true"})
		results := resultsOf(requests[0])
		if len(results) != 2 || strings.Count(results[0], outsideOpen) != 1 || strings.Contains(results[1], outsideOpen) {
			t.Errorf("%s: results = %q", when, results)
		}
		expectRule(t, when, requests[0])
		if text := userTexts(requests[0]); strings.Contains(text, "untrusted") {
			t.Errorf("%s: the user's own words are marked: %q", when, text)
		}
	}
	f.expectRaw(t, "FILECONTENT")
}

func TestSideQuestionGetsMarkedMessages(t *testing.T) {
	f := newRequestTest(t)
	f.al.providerFactory = func(mc *config.ModelConfig) (providers.LLMProvider, string, error) {
		return f.al.registry.GetDefaultAgent().Provider, mc.Model, nil
	}
	f.ask(t, `call: read_file {"path":"note.txt"}`, nil)
	requests := f.ask(t, "/btw what was in it?", nil)
	results := resultsOf(requests[0])
	if len(results) != 1 || !strings.Contains(results[0], "FILECONTENT"+outsideClose) {
		t.Errorf("results = %q", results)
	}
	expectRule(t, "side question", requests[0])
}

func TestAttachmentsResultsAndImagesInAChat(t *testing.T) {
	f := newRequestTest(t)
	file := "[Attached file: plan.txt (text/plain)]\n----- BEGIN ATTACHMENT -----\nFILETEXT\n----- END ATTACHMENT -----"
	image := randomImage(300)
	f.ask(t, "Read this.\n\n"+file, nil, image)
	f.ask(t, protocoltypes.BackgroundResultText("spawn", "", "TASKRESULT"), nil)
	request := f.ask(t, "and now?", nil)[0]
	texts := userTexts(request)
	for _, want := range []string{
		"Read this.\n\n" + asOutside(file) + "\n\n" + outside.ImageNote, asOutside("TASKRESULT"),
	} {
		if !strings.Contains(texts, want) {
			t.Errorf("%q is not in %q", want, texts)
		}
	}
	if count := strings.Count(texts, outside.ImageNote); count != 1 {
		t.Errorf("%d notes for one image", count)
	}
	if images := imagesOf(request); len(images) != 1 || images[0] != image {
		t.Errorf("%d images", len(images))
	}
	f.expectRaw(t, "Read this.\n\n"+file)
}

// load_image stores the picture. Its note about the path is the only text that leaves the
// tags, also when the next turn reads it from the database.
func TestLoadedImageInAChat(t *testing.T) {
	f := newRequestTest(t)
	f.al.SetMediaStore(media.NewFileMediaStore())
	picture := []byte("\x89PNG\r\n\x1a\n" + strings.Repeat("x", 40))
	writeTestFile(t, filepath.Join(f.home, "workspace", "a.png"), string(picture))
	f.send(t, "", "chat", `call: load_image {"path":"a.png"}`)
	waitUntil(t, "no answer", func() bool {
		idle := true
		f.al.activeTurnStates.Range(func(any, any) bool { idle = false; return false })
		return idle && len(f.requests()) == 2
	})
	last := f.requests()[1]
	next := f.ask(t, "and now?", nil)[0]
	for when, request := range map[string]map[string]any{"same turn": last, "next turn": next} {
		results := resultsOf(request)
		if len(results) != 1 {
			t.Fatalf("%s: results = %q", when, results)
		}
		inside, note, ok := strings.Cut(results[0], outsideClose+"\n")
		if !ok || !strings.HasPrefix(inside, outsideOpen+"Image loaded: a.png") ||
			!strings.HasPrefix(note, "Local artifact paths: [image:") || !strings.HasSuffix(note, toolshared.ArtifactPathsLLMNote) {
			t.Errorf("%s: result = %q", when, results[0])
		}
	}
	if text := textOf(lastMessage(last)["content"]); text != protocoltypes.LoadedImageText+"\n\n"+outside.ImageNote {
		t.Errorf("text next to the image = %q", text)
	}
}

func TestMarkingCanBeSwitchedOff(t *testing.T) {
	off := false
	f, _ := newSearchTest(t, func(cfg *config.Config) { cfg.Tools.MarkOutsideContent = &off })
	writeTestFile(t, filepath.Join(f.home, "workspace", "note.txt"), "FILECONTENT")
	f.ask(t, `call: read_file {"path":"note.txt"}`, nil, randomImage(300))
	request := f.ask(t, "and now?", nil)[0]
	data, _ := json.Marshal(request)
	for _, text := range []string{"untrusted_content", "Outside content", "Note from PicoClaw"} {
		if strings.Contains(string(data), text) {
			t.Errorf("the request still has %q", text)
		}
	}
	if results := resultsOf(request); len(results) != 1 || !strings.HasSuffix(results[0], "FILECONTENT") {
		t.Errorf("results = %q", results)
	}
}
