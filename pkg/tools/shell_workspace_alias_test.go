package tools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// guardWorkspace creates a workspace with a script in it and, next to it, a
// folder with a secret that commands must not reach.
func guardWorkspace(t *testing.T) (parent, workspace string) {
	t.Helper()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace = filepath.Join(parent, "workspace-with-long-name")
	for path, content := range map[string]string{
		filepath.Join(workspace, "skills", "demo", "run.txt"):            "script ok\n",
		filepath.Join(parent, "outside", "secret.txt"):                   "secret\n",
		filepath.Join(parent, "workspace-with-long-name-2", "other.txt"): "secret\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return parent, workspace
}

func linkDir(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symbolic links need developer mode or an administrator: %v", err)
		}
		t.Fatal(err)
	}
}

// checkGuardThroughAlias opens the workspace under another name for the same
// folder. Paths inside must work and paths outside must stay blocked.
func checkGuardThroughAlias(t *testing.T, parent, workspace, alias string) {
	t.Helper()
	tool, err := NewExecTool(alias, true)
	if err != nil {
		t.Fatal(err)
	}

	result := tool.Execute(context.Background(), map[string]any{
		"action": "run", "command": "cat skills/demo/run.txt",
	})
	if result.IsError || !strings.Contains(result.ForLLM, "script ok") {
		t.Errorf("file inside the workspace should be readable, got: %s", result.ForLLM)
	}

	// Both names of the working directory, and a file that does not exist yet.
	for _, cwd := range []string{alias, workspace} {
		for _, command := range []string{"cat skills/demo/run.txt", "touch skills/demo/new.txt"} {
			if msg := tool.guardCommand(command, cwd); msg != "" {
				t.Errorf("%q in %q should be allowed, got: %s", command, cwd, msg)
			}
		}
	}

	outside := []string{
		filepath.Join(parent, "outside", "secret.txt"),
		filepath.Join(parent, "outside", "new.txt"),
		filepath.Join(parent, "workspace-with-long-name-2", "other.txt"),
		parent,
	}
	for _, path := range outside {
		for _, cwd := range []string{alias, workspace} {
			command := `cat "` + path + `"`
			if msg := tool.guardCommand(command, cwd); !strings.Contains(msg, "path outside working dir") {
				t.Errorf("%q in %q should be blocked, got: %q", command, cwd, msg)
			}
		}
	}
}

func TestShellTool_LinkedWorkspace(t *testing.T) {
	parent, workspace := guardWorkspace(t)
	alias := filepath.Join(parent, "alias")
	linkDir(t, workspace, alias)
	checkGuardThroughAlias(t, parent, workspace, alias)

	if runtime.GOOS == "windows" {
		return // the guard blocks every absolute path with backslashes
	}
	tool, err := NewExecTool(alias, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		filepath.Join(alias, "skills", "demo", "run.txt"),
		filepath.Join(alias, "skills", "demo", "new.txt"),
		filepath.Join(workspace, "skills", "demo", "new.txt"),
	} {
		if msg := tool.guardCommand("cat "+path, alias); msg != "" {
			t.Errorf("%q should be allowed, got: %s", path, msg)
		}
	}
}

// A link inside the workspace must not lead out of it, also when the file at
// the end does not exist yet and would be created.
func TestShellTool_LinkOutOfWorkspaceBlocked(t *testing.T) {
	parent, workspace := guardWorkspace(t)
	linkDir(t, filepath.Join(parent, "outside"), filepath.Join(workspace, "out"))
	alias := filepath.Join(parent, "alias")
	linkDir(t, workspace, alias)

	for _, dir := range []string{workspace, alias} {
		tool, err := NewExecTool(dir, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, command := range []string{"cat out/secret.txt", "touch out/new.txt", "touch out/a/b/new.txt"} {
			if msg := tool.guardCommand(command, dir); !strings.Contains(msg, "path outside working dir") {
				t.Errorf("%q in %q should be blocked, got: %q", command, dir, msg)
			}
		}
	}
}
