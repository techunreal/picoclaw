package fstools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// linkFolder links two folders without special rights: with a junction on Windows
// and a symbolic link elsewhere.
func linkFolder(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		return
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
}

func linkTestFolders(t *testing.T) (root, workspace, outside string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace, outside = filepath.Join(root, "workspace"), filepath.Join(root, "outside")
	for _, dir := range []string{filepath.Join(workspace, "docs"), filepath.Join(outside, "deep")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkFolder(t, outside, filepath.Join(workspace, "out"))
	return root, workspace, outside
}

func TestResolveLinks(t *testing.T) {
	root, workspace, outside := linkTestFolders(t)
	linkFolder(t, filepath.Join(workspace, "out"), filepath.Join(workspace, "twice"))
	linkFolder(t, filepath.Join(workspace, "docs"), filepath.Join(workspace, "in"))
	gone := filepath.Join(root, "gone")
	if err := os.Mkdir(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	linkFolder(t, gone, filepath.Join(workspace, "dangling"))
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}

	for path, want := range map[string]string{
		"docs":                      filepath.Join(workspace, "docs"),
		"docs/new/file.txt":         filepath.Join(workspace, "docs", "new", "file.txt"),
		"*.go":                      filepath.Join(workspace, "*.go"),
		"out":                       outside,
		"out/secret.txt":            filepath.Join(outside, "secret.txt"),
		"out/new/file.txt":          filepath.Join(outside, "new", "file.txt"),
		"twice/deep":                filepath.Join(outside, "deep"),
		"in/x":                      filepath.Join(workspace, "docs", "x"),
		"dangling":                  gone,
		"dangling/x":                filepath.Join(gone, "x"),
		"missing/../out/secret.txt": filepath.Join(outside, "secret.txt"),
	} {
		got, err := ResolveLinks(workspace + string(filepath.Separator) + filepath.FromSlash(path))
		if err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", path, got, err, want)
		}
	}

	// Two folders that lead to each other.
	first, second := filepath.Join(workspace, "first"), filepath.Join(workspace, "second")
	if err := os.Mkdir(second, 0o755); err != nil {
		t.Fatal(err)
	}
	linkFolder(t, second, first)
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	linkFolder(t, first, second)
	if got, err := ResolveLinks(filepath.Join(first, "x")); err == nil {
		t.Errorf("a loop led to %q", got)
	}
}

// The file tools open everything through os.Root, which does not follow links out
// of the workspace, junctions included.
func TestFileTools_JunctionCannotLeadOut(t *testing.T) {
	_, workspace, outside := linkTestFolders(t)
	for _, tool := range []interface {
		Name() string
		Execute(context.Context, map[string]any) *ToolResult
	}{
		NewReadFileTool(workspace, true, 0), NewReadFileLinesTool(workspace, true, 0), NewListDirTool(workspace, true),
		NewWriteFileTool(workspace, true), NewEditFileTool(workspace, true), NewAppendFileTool(workspace, true),
	} {
		for _, path := range []string{"out/secret.txt", "out/new.txt", filepath.Join(workspace, "out", "secret.txt")} {
			result := tool.Execute(context.Background(), map[string]any{
				"path": path, "content": "x", "old_text": "secret", "new_text": "x", "overwrite": true,
			})
			if !result.IsError {
				t.Errorf("%s %s: %s", tool.Name(), path, result.ForLLM)
			}
		}
	}
	entries, _ := os.ReadDir(outside)
	data, _ := os.ReadFile(filepath.Join(outside, "secret.txt"))
	if len(entries) != 2 || string(data) != "secret" {
		t.Errorf("outside changed: %v, %q", entries, data)
	}
}

// An allowed folder is opened without os.Root, so a junction in it has to be
// resolved before.
func TestAllowedPath_JunctionCannotLeadOut(t *testing.T) {
	root, workspace, outside := linkTestFolders(t)
	shared := filepath.Join(root, "shared")
	if err := os.Mkdir(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	linkFolder(t, outside, filepath.Join(shared, "out"))
	allowed := []*regexp.Regexp{regexp.MustCompile("^" + regexp.QuoteMeta(shared) + `(?:/|\\|$)`)}

	result := NewReadFileTool(workspace, true, 0, allowed).Execute(context.Background(),
		map[string]any{"path": filepath.Join(shared, "out", "secret.txt")})
	if !result.IsError || strings.Contains(result.ForLLM, "\nsecret") {
		t.Errorf("read: %s", result.ForLLM)
	}
	result = NewWriteFileTool(workspace, true, allowed).Execute(context.Background(),
		map[string]any{"path": filepath.Join(shared, "out", "new.txt"), "content": "x"})
	if !result.IsError {
		t.Errorf("write: %s", result.ForLLM)
	}
	result = NewWriteFileTool(workspace, true, allowed).Execute(context.Background(),
		map[string]any{"path": filepath.Join(shared, "new.txt"), "content": "x"})
	if result.IsError {
		t.Errorf("write to the allowed folder: %s", result.ForLLM)
	}
}
