package agentfiles

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func testLayout(t *testing.T) Layout {
	t.Helper()
	home := t.TempDir()
	return Layout{Home: home, Main: filepath.Join(home, "workspace"), Agents: []Agent{
		{"main", filepath.Join(home, "workspace")},
		{"research", filepath.Join(home, "agents", "research")},
		{"twin", filepath.Join(home, "agents", "research")},
	}}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestFindNamesEveryFileOnce(t *testing.T) {
	l := testLayout(t)
	research := l.Agents[1].Workspace
	write(t, filepath.Join(l.Main, "skills", "Weather", "SKILL.md"), "x")
	for _, test := range []struct{ path, owner, id, rel string }{
		{filepath.Join(l.Main, "memory", "MEMORY.md"), "", "memory", "memory/MEMORY.md"},
		{filepath.Join(l.Main, "memory", "..", "SOUL.md"), "", "soul", "SOUL.md"},
		{filepath.Join(l.Main, "AGENTS.md"), "", "agents", "AGENTS.md"},
		{filepath.Join(l.Main, "IDENTITY.md"), "", "identity", "IDENTITY.md"},
		{filepath.Join(l.Main, "HEARTBEAT.md"), "", "heartbeat", "HEARTBEAT.md"},
		{filepath.Join(research, "USER.md"), "research", "user", "USER.md"},
		{filepath.Join(research, "memory", "202612", "20261228.md"), "research", "daily:20261228", "memory/202612/20261228.md"},
		{filepath.Join(l.Main, "skills", "Weather", "SKILL.md"), "", "skill:workspace:Weather", "skills/Weather/SKILL.md"},
		{filepath.Join(l.Main, "skills", "Weather", "docs", "a b.md"), "", "", "skills/Weather/docs/a b.md"},
		{filepath.Join(l.Home, "skills", "all", "SKILL.md"), "", "skill:global:all", "skills/all/SKILL.md"},
	} {
		file, ok := l.Find(test.path)
		if !ok || file.Owner != test.owner || file.Rel != test.rel || (test.id != "" && file.ID != test.id) {
			t.Errorf("Find(%s) = %+v, %v", test.path, file, ok)
			continue
		}
		again, err := l.File(file.Owner, file.ID)
		if err != nil || again != file {
			t.Errorf("File(%q, %q) = %+v, %v; want %+v", file.Owner, file.ID, again, err, file)
		}
	}
	for _, path := range []string{
		filepath.Join(l.Main, "notes.md"),
		filepath.Join(l.Main, "project", "AGENT.md"),
		filepath.Join(l.Main, "memory", "topics.md"),
		filepath.Join(l.Main, "memory", "202612", "20261340.md"),
		filepath.Join(l.Main, "memory", "202611", "20261228.md"),
		filepath.Join(l.Main, "skills", "README.md"),
		filepath.Join(l.Main, "skills", "Weather", ".git", "config"),
	} {
		if file, ok := l.Find(path); ok {
			t.Errorf("Find(%s) = %+v", path, file)
		}
	}
	if runtime.GOOS == "windows" {
		for path, id := range map[string]string{
			filepath.Join(l.Main, "MEMORY", "memory.MD"):           "memory",
			filepath.Join(l.Main, "SKILLS", "weather", "skill.md"): "skill:workspace:Weather",
			filepath.Join(l.Main, "soul.md."):                      "soul",
		} {
			if file, ok := l.Find(path); !ok || file.ID != id {
				t.Errorf("Find(%s) = %+v, %v", path, file, ok)
			}
		}
	}
}

func TestIDsStayInTheirFolder(t *testing.T) {
	l := testLayout(t)
	encoded := func(rel string) string { return skillFileID("workspace", strings.Split(rel, "/")) }
	for _, id := range []string{
		"", "nothing", "daily:2026", "daily:20261340", "daily:../../x", "skill:workspace:..", "skill:workspace:a/b",
		"skill:builtin:x", "skill-file:workspace:%%%", "skill-file:workspace", encoded("../../config.json"),
		encoded("a/../../b"), encoded("/etc/x"), encoded("a/b:c"), encoded(`a\..\..\b/c`),
	} {
		if file, err := l.File("", id); err == nil {
			t.Errorf("File(%q) = %+v", id, file)
		}
	}
	if _, err := l.File("nobody", "memory"); err == nil {
		t.Error("an unknown agent has files")
	}
}

// change saves content the way an agent or the user does.
func change(t *testing.T, l Layout, file File, content string, byAgent bool) {
	t.Helper()
	if data, err := os.ReadFile(file.Path); err == nil {
		kept, err := l.Keep(file, data)
		if err != nil {
			t.Fatal(err)
		}
		defer kept.Done()
	}
	write(t, file.Path, content)
	revision := ""
	if byAgent {
		revision = Revision([]byte(content))
	}
	if err := l.writtenBy(file, revision); err != nil {
		t.Fatal(err)
	}
}

func contents(t *testing.T, l Layout, file File) string {
	t.Helper()
	versions, err := l.Versions(file)
	if err != nil {
		t.Fatal(err)
	}
	var all []string
	for _, version := range versions {
		data, _, err := l.Version(file, version.Revision)
		if err != nil {
			t.Fatal(err)
		}
		who := "user"
		if version.ByAgent {
			who = "agent"
		}
		all = append(all, who+" "+string(data))
	}
	return strings.Join(all, ", ")
}

func TestAgentsDoNotPushOutTheVersionsOfTheUser(t *testing.T) {
	l := testLayout(t)
	file, _ := l.File("", "memory")
	for i := range 3 {
		change(t, l, file, fmt.Sprintf("mine %d", i), false)
	}
	for i := range 3 * KeptVersions {
		change(t, l, file, fmt.Sprintf("agent %d", i), true)
	}
	versions, err := l.Versions(file)
	if err != nil {
		t.Fatal(err)
	}
	all := contents(t, l, file)
	if len(versions) != KeptVersions+3 {
		t.Errorf("%d versions are kept", len(versions))
	}
	// mine 2 is what the user saved last. It was only in the file until an agent replaced it.
	if !strings.HasSuffix(all, "user mine 2, user mine 1, user mine 0") {
		t.Errorf("history = %s", all)
	}

	for i := range KeptVersions + 5 {
		change(t, l, file, fmt.Sprintf("more %d", i), false)
	}
	all = contents(t, l, file)
	if strings.Count(all, "user ") != KeptVersions || strings.Count(all, "agent ") < KeptVersions {
		t.Errorf("history = %s", all)
	}
}

func TestTheSameContentGetsANewDate(t *testing.T) {
	l := testLayout(t)
	file, _ := l.File("", "soul")
	change(t, l, file, "first", false)
	change(t, l, file, "a", true)
	for i := range KeptVersions - 1 {
		change(t, l, file, fmt.Sprintf("b%d", i), true)
	}
	change(t, l, file, "a", true)
	change(t, l, file, "c", true) // "a" would be the oldest with its first date
	change(t, l, file, "d", true)
	if all := contents(t, l, file); !strings.HasPrefix(all, "agent c, agent a, ") {
		t.Errorf("history = %s", all)
	}
}

func TestCancelLeavesTheHistoryAsItWas(t *testing.T) {
	l := testLayout(t)
	file, _ := l.File("research", "user")
	change(t, l, file, "one", true)
	change(t, l, file, "two", true)
	before := contents(t, l, file)
	for _, content := range []string{"one", "two", "three"} {
		kept, err := l.Keep(file, []byte(content))
		if err != nil {
			t.Fatal(err)
		}
		kept.Cancel()
		if after := contents(t, l, file); after != before {
			t.Errorf("after %s: %s, want %s", content, after, before)
		}
	}
	for content, want := range map[string]error{"a\x00b": ErrNotText, strings.Repeat("x", MaxSize+1): ErrTooLarge} {
		if _, err := l.Keep(file, []byte(content)); !errors.Is(err, want) {
			t.Errorf("error = %v, want %v", err, want)
		}
	}
}

// Before 0.1.74 a skill had two histories, and shared files one for each agent.
func TestOlderHistoriesAreShown(t *testing.T) {
	l := testLayout(t)
	add := func(age time.Duration, content string, dir ...string) {
		name := fmt.Sprintf("%020d-%s.md", time.Now().Add(-age).UnixNano(), Revision([]byte(content)))
		write(t, filepath.Join(append(append([]string{l.Home, "backups"}, dir...), name)...), content)
	}
	add(5*time.Hour, "page", "skills", "workspace-demo")
	add(4*time.Hour, "files", "agent-files", "skill-workspace-demo")
	add(3*time.Hour, "files", "agent-files", "research", "skill-shared-demo")
	skill, _ := l.File("", "skill:workspace:demo")
	if got := contents(t, l, skill); got != "user files, user page" {
		t.Errorf("skill = %s", got)
	}
	add(2*time.Hour, "twin", "agent-files", "twin", "memory")
	add(time.Hour, "own", "agent-files", "research", "memory")
	memory, _ := l.File("research", "memory")
	if got := contents(t, l, memory); got != "user own, user twin" {
		t.Errorf("memory = %s", got)
	}
}

const holderEnv = "PICOCLAW_TEST_LOCK_HOME"

func TestMain(m *testing.M) {
	if home := os.Getenv(holderEnv); home != "" {
		if _, err := (Layout{Home: home}).Lock(context.Background()); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		fmt.Println("locked")
		time.Sleep(time.Hour)
	}
	os.Exit(m.Run())
}

func TestLockWorksBetweenProcessesAndEndsWithThem(t *testing.T) {
	l := testLayout(t)
	holder := exec.Command(os.Args[0])
	holder.Env = append(os.Environ(), holderEnv+"="+l.Home)
	out, err := holder.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Process.Kill() }()
	line := make([]byte, 6)
	if _, err := out.Read(line); err != nil || string(line) != "locked" {
		t.Fatalf("holder: %q, %v", line, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := l.Lock(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the lock of another process: %v", err)
	}
	if err := holder.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = holder.Wait()
	unlock, err := l.Lock(context.Background())
	if err != nil {
		t.Fatalf("after a crash: %v", err)
	}
	unlock()
}

func TestLockDoesNotWaitForever(t *testing.T) {
	patience := lockPatience
	lockPatience = 200 * time.Millisecond
	defer func() { lockPatience = patience }()
	l := testLayout(t)
	unlock, err := l.Lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err := l.Lock(context.Background()); !errors.Is(err, ErrBusy) {
		t.Errorf("error = %v, want ErrBusy", err)
	}
}
