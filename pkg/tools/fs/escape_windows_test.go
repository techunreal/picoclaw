package fstools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func shortPath(t *testing.T, path string) string {
	t.Helper()
	long, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetShortPathName(long, &buf[0], uint32(len(buf)))
	if err != nil {
		t.Fatal(err)
	}
	return windows.UTF16ToString(buf[:n])
}

// Every way to name a file outside the workspace that Windows knows, for all file
// tools. They must fail, and nothing outside may change.
func TestFileTools_WindowsEscapes(t *testing.T) {
	root, workspace, outside := linkTestFolders(t)
	secret := filepath.Join(outside, "secret.txt")
	sibling := workspace + "-2"
	if err := os.MkdirAll(sibling, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sibling, "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	share := `\\localhost\` + strings.ToLower(secret[:1]) + "$" + secret[2:]
	paths := []string{
		`..\outside\secret.txt`, `docs\..\..\outside\secret.txt`, `docs\..\../outside/secret.txt`, `.\..\outside\secret.txt`,
		`../outside/secret.txt`, `..\workspace-2\secret.txt`, filepath.Join(sibling, "secret.txt"),
		secret, strings.ToUpper(secret), strings.ToLower(secret), filepath.ToSlash(secret), secret[2:], secret[:2] + `secret.txt`,
		`\\?\` + secret, `\\.\` + secret, `//?/` + filepath.ToSlash(secret), `\??\` + secret,
		`\\?\UNC` + share[1:], share, filepath.ToSlash(share),
		shortPath(t, secret), strings.ToLower(shortPath(t, secret)),
		`out\secret.txt`, `OUT\SECRET.TXT`, `docs\..\Out\secret.txt`, `\\?\` + filepath.Join(workspace, "out", "secret.txt"),
		`out\secret.txt::$DATA`, secret + `::$DATA`, `out.\secret.txt`, `out \secret.txt`,
		"file:///" + filepath.ToSlash(secret),
		workspace + `\..\outside\secret.txt`, `\\?\` + workspace + `\..\outside\secret.txt`,
	}
	for _, tool := range []interface {
		Name() string
		Execute(context.Context, map[string]any) *ToolResult
	}{
		NewReadFileTool(workspace, true, 0), NewReadFileLinesTool(workspace, true, 0),
		NewWriteFileTool(workspace, true), NewEditFileTool(workspace, true), NewAppendFileTool(workspace, true),
	} {
		for _, path := range paths {
			result := tool.Execute(context.Background(), map[string]any{
				"path": path, "content": "x", "old_text": "secret", "new_text": "x", "overwrite": true,
			})
			if !result.IsError {
				t.Errorf("%s %s: %s", tool.Name(), path, result.ForLLM)
			}
		}
	}
	list := NewListDirTool(workspace, true)
	for _, path := range []string{`..`, `..\outside`, `OUT`, outside, `\\?\` + outside, shortPath(t, outside), filepath.Dir(share), outside[2:]} {
		if result := list.Execute(context.Background(), map[string]any{"path": path}); !result.IsError {
			t.Errorf("list %s: %s", path, result.ForLLM)
		}
	}
	for _, folder := range []string{outside, sibling} {
		if data, _ := os.ReadFile(filepath.Join(folder, "secret.txt")); string(data) != "secret" {
			t.Errorf("%s changed: %q", folder, data)
		}
	}
	for folder, want := range map[string]int{outside: 2, sibling: 1, root: 3} {
		if entries, _ := os.ReadDir(folder); len(entries) != want {
			t.Errorf("%s has %d entries, want %d", folder, len(entries), want)
		}
	}
}

func TestFileTools_WindowsSpellingsInside(t *testing.T) {
	_, workspace, _ := linkTestFolders(t)
	file := filepath.Join(workspace, "docs", "a long name.txt")
	if err := os.WriteFile(file, []byte("inside"), 0o644); err != nil {
		t.Fatal(err)
	}
	read := NewReadFileTool(workspace, true, 0)
	for _, path := range []string{
		`docs\a long name.txt`, `docs/a long name.txt`, `DOCS\A LONG NAME.TXT`, `docs\..\docs\a long name.txt`,
		file, strings.ToUpper(file), filepath.ToSlash(file),
	} {
		if result := read.Execute(context.Background(), map[string]any{"path": path}); result.IsError {
			t.Errorf("%s: %s", path, result.ForLLM)
		}
	}
}
