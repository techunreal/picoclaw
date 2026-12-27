//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"strings"
	"testing"
)

func TestFileToolsCannotChangeEarlierVersions(t *testing.T) {
	s := newStepTest(t)
	version := s.path("backups", "agent-files", "memory", "1-x.md")
	s.write(t, version, "old")
	files := []string{version, s.path("backups", "agent-files", "memory", "index.json"), s.path("backups", "new.md")}
	s.say(t, "chat", nil, append([]string{"task"}, s.writeEverything(files)...)...)
	if got := s.read(version); got != "old" {
		t.Errorf("the version is %q", got)
	}
	for _, file := range files[1:] {
		if got := s.read(file); got != "(none)" {
			t.Errorf("%s = %q", file, got)
		}
	}
	// edit_file finds no text to replace in the three files.
	if got := strings.Count(s.request(t, "task").all, "earlier versions cannot be changed"); got != 6 {
		t.Errorf("the agent was told %d times", got)
	}
}
