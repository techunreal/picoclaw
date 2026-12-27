//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/tools"
)

const (
	rememberRule = "if something seems memorable, update"
	askFirstRule = "only when the user explicitly asks"
	noMemoryRule = "nothing can be saved to memory"
	knownFact    = "KNOWNFACT"
)

// delegated is a message that lets the main agent hand lines to the agent research.
func delegated(lines ...string) string {
	return call("delegate", map[string]any{"agent_id": "research", "task": strings.Join(lines, "\n")})
}

func TestMemoryRuleFollowsTheChat(t *testing.T) {
	t.Cleanup(func() { SetMemoryEnabled(true) })
	s := newStepTest(t)
	s.write(t, s.path("workspace", "memory", "MEMORY.md"), knownFact)
	s.write(t, s.path("agents", "research", "memory", "MEMORY.md"), knownFact)
	off := map[string]string{"memory_enabled": "false"}
	for _, test := range []struct {
		name   string
		raw    map[string]string
		global bool
		rule   string
		memory bool
	}{
		{"on", nil, true, rememberRule, true},
		{"off in the chat", off, true, askFirstRule, false},
		{"off for all", nil, false, askFirstRule, false},
		{"on in the chat, off for all", map[string]string{"memory_enabled": "true"}, false, askFirstRule, false},
		{"incognito", incognitoRaw, true, noMemoryRule, false},
		{"incognito, off for all", incognitoRaw, false, noMemoryRule, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			SetMemoryEnabled(test.global)
			chat := strings.NewReplacer(" ", "-", ",", "").Replace(test.name)
			s.say(t, chat, test.raw, "question "+chat, delegated("subtask "+chat))
			for _, who := range []string{"question " + chat, "subtask " + chat} {
				system := s.request(t, who).system
				for _, rule := range []string{rememberRule, askFirstRule, noMemoryRule} {
					if has := strings.Contains(system, rule); has != (rule == test.rule) {
						t.Errorf("%s: rule %q = %v", who, rule, has)
					}
				}
				if has := strings.Contains(system, knownFact); has != test.memory {
					t.Errorf("%s: the memory is in the prompt = %v, want %v", who, has, test.memory)
				}
			}
		})
	}
}

// memoryFiles are the files that an incognito chat must not write, of both agents.
func (s *stepTest) memoryFiles() []string {
	day := time.Now().Format("20060102")
	return []string{
		s.path("workspace", "memory", "MEMORY.md"),
		s.path("workspace", "memory", day[:6], day+".md"),
		s.path("workspace", "memory", "topics.md"),
		s.path("agents", "research", "memory", "MEMORY.md"),
		s.path("agents", "research", "memory", day[:6], day+".md"),
	}
}

func (s *stepTest) writeEverything(files []string) []string {
	var lines []string
	for _, file := range files {
		lines = append(lines,
			call("append_file", map[string]any{"path": file, "content": secretQuestion}),
			call("write_file", map[string]any{"path": file, "content": secretQuestion, "overwrite": true}),
			call("edit_file", map[string]any{"path": file, "old_text": knownFact, "new_text": secretQuestion}))
	}
	return lines
}

func TestIncognitoChatCannotWriteMemory(t *testing.T) {
	s := newStepTest(t)
	files := s.memoryFiles()
	for _, file := range files[:len(files)-1] {
		s.write(t, file, knownFact)
	}
	check := func(t *testing.T, task string) {
		t.Helper()
		for i, file := range files {
			want := knownFact
			if i == len(files)-1 {
				want = "(none)"
			}
			if got := s.read(file); got != want {
				t.Errorf("%s = %q", file, got)
			}
		}
		if got := strings.Count(s.request(t, task).all, "nothing can be saved to memory or daily notes"); got < 3*len(files) {
			t.Errorf("the agent was told %d times, want %d", got, 3*len(files))
		}
	}
	t.Run("chat", func(t *testing.T) {
		s.say(t, "ghost", incognitoRaw, s.writeEverything(files)...)
		check(t, "call: append_file")
	})
	t.Run("sub-agent", func(t *testing.T) {
		s.say(t, "ghost", incognitoRaw, delegated(append([]string{"subtask"}, s.writeEverything(files)...)...))
		check(t, "subtask")
	})
	t.Run("scheduled task", func(t *testing.T) {
		ctx := tools.WithToolIncognito(context.Background(), true)
		task := strings.Join(append([]string{"scheduled"}, s.writeEverything(files)...), "\n")
		if _, err := s.al.ProcessAsAgent(ctx, "research", task, "agent:cron-1-x", "cli", "direct"); err != nil {
			t.Fatal(err)
		}
		check(t, "scheduled")
	})
	t.Run("other files", func(t *testing.T) {
		soul := s.path("workspace", "SOUL.md")
		s.say(t, "ghost", incognitoRaw, call("write_file", map[string]any{"path": soul, "content": "new", "overwrite": true}))
		if got := s.read(soul); got != "new" {
			t.Errorf("SOUL.md = %q", got)
		}
	})
	t.Run("ordinary chat without memory", func(t *testing.T) {
		s.say(t, "off", map[string]string{"memory_enabled": "false"},
			call("append_file", map[string]any{"path": files[0], "content": "+"}))
		if got := s.read(files[0]); got != knownFact+"+" {
			t.Errorf("MEMORY.md = %q", got)
		}
	})
}
