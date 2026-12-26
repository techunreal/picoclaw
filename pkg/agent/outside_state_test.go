//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/session"
)

func (f *requestTest) outsideContent(t *testing.T) (seen, known bool) {
	t.Helper()
	store := f.al.registry.GetDefaultAgent().Sessions.(session.OutsideContentStore)
	return store.SessionOutsideContent(f.sessionKey(t))
}

func TestOutsideStateOfAChat(t *testing.T) {
	attachment := "look\n\n[Attached file: a.txt]\n----- BEGIN ATTACHMENT -----\nTEXT\n----- END ATTACHMENT -----"
	for name, test := range map[string]struct {
		text  string
		media []string
		want  bool
	}{
		"words":         {text: "hello"},
		"own file":      {text: `call: read_file {"path":"note.txt"}`},
		"command":       {text: `call: exec {"action":"run","command":"echo hello"}`},
		"package":       {text: `call: exec {"action":"list","command":"npm install left-pad"}`},
		"page":          {text: `call: web_fetch {"url":"http://127.0.0.1:1/"}`, want: true},
		"download":      {text: `call: exec {"action":"list","command":"curl https://example.com"}`, want: true},
		"attached file": {text: attachment, want: true},
		"image":         {text: "look", media: []string{"data:image/png;base64,iVBORw0KGgo="}, want: true},
		"voice":         {text: "hello", media: []string{"data:audio/ogg;base64,AAAA"}},
		"sub-agent":     {text: `call: subagent {"task":"go\ncall: web_fetch {\"url\":\"http://127.0.0.1:1/\"}"}`, want: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRequestTest(t)
			f.ask(t, test.text, nil, test.media...)
			f.ask(t, "and now?", nil)
			if seen, known := f.outsideContent(t); seen != test.want || !known {
				t.Errorf("seen = %v, known = %v", seen, known)
			}
		})
	}
}

// Chats from 0.1.72 have no such field, so their history decides.
func TestOutsideStateOfAnOldChat(t *testing.T) {
	field := regexp.MustCompile(`,?\s*"outside_content":\s*(true|false)`)
	for name, test := range map[string]struct {
		text    string
		summary string
		want    bool
	}{
		"words":     {text: "hello"},
		"own file":  {text: `call: read_file {"path":"note.txt"}`},
		"page":      {text: `call: web_fetch {"url":"http://127.0.0.1:1/"}`, want: true},
		"shortened": {text: "hello", summary: "The user asked for something.", want: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRequestTest(t)
			f.ask(t, test.text, nil)
			f.ask(t, "more", nil)
			sessions := f.al.registry.GetDefaultAgent().Sessions
			if test.summary != "" {
				sessions.SetSummary(f.sessionKey(t), test.summary)
			}
			files, _ := filepath.Glob(filepath.Join(f.home, "workspace", "sessions", "*.meta.json"))
			for _, file := range files {
				data, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, field.ReplaceAll(data, nil), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if _, known := f.outsideContent(t); known {
				t.Fatal("the field is still there")
			}
			f.ask(t, "and now?", nil)
			if seen, known := f.outsideContent(t); seen != test.want || !known {
				t.Errorf("seen = %v, known = %v", seen, known)
			}
		})
	}
}

func TestOutsideStateOfAnIncognitoChatStaysInMemory(t *testing.T) {
	f := newRequestTest(t)
	f.ask(t, `call: web_fetch {"url":"http://127.0.0.1:1/"}`, map[string]string{"incognito": "true"})
	keys := f.al.incognitoChat("pico", "pico:chat").sessionKeys()
	store := f.al.registry.GetDefaultAgent().Sessions.(session.OutsideContentStore)
	if seen, _ := store.SessionOutsideContent(keys[0]); !seen {
		t.Error("the page does not count")
	}
	_ = filepath.WalkDir(f.home, func(path string, entry os.DirEntry, _ error) error {
		if entry != nil && !entry.IsDir() {
			if data, _ := os.ReadFile(path); strings.Contains(string(data), "outside_content") {
				t.Errorf("%s has the state", path)
			}
		}
		return nil
	})
}

type ownToolProvider struct{ providers.LLMProvider }

func (ownToolProvider) RunsOwnTools() bool { return true }

func TestOutsideStateWithAProviderThatRunsItsOwnTools(t *testing.T) {
	f := newRequestTest(t)
	agent := f.al.registry.GetDefaultAgent()
	agent.Provider = ownToolProvider{agent.Provider}
	f.ask(t, "hello", nil)
	if seen, _ := f.outsideContent(t); !seen {
		t.Error("nobody knows what the provider has read, but it does not count")
	}
}
