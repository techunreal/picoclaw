package fstools

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// WriteGuard can refuse a change before a file tool saves it. path is the file as
// the model named it, data its complete new content.
type WriteGuard func(path string, data []byte) error

// guardedFs asks a WriteGuard before every write. Every file tool saves through
// its fileSystem, so none of them can go around it.
type guardedFs struct {
	fileSystem
	workspace string // base of relative paths; empty when they are not limited to one
	guard     WriteGuard
}

func (g *guardedFs) WriteFile(path string, data []byte) error {
	named := path
	if g.workspace != "" && !filepath.IsAbs(named) {
		named = filepath.Join(g.workspace, named)
	}
	if err := g.guard(named, data); err != nil {
		return err
	}
	return g.fileSystem.WriteFile(path, data)
}

func guardFs(inner fileSystem, guard WriteGuard) fileSystem {
	workspace := ""
	switch limited := inner.(type) {
	case *sandboxFs:
		workspace = limited.workspace
	case *whitelistFs:
		workspace = limited.sandbox.workspace
	}
	return &guardedFs{fileSystem: inner, workspace: workspace, guard: guard}
}

// SetWriteGuard makes the tool ask guard before it saves a file.
func (t *WriteFileTool) SetWriteGuard(guard WriteGuard) { t.fs = guardFs(t.fs, guard) }

// SetWriteGuard makes the tool ask guard before it saves a file.
func (t *EditFileTool) SetWriteGuard(guard WriteGuard) { t.fs = guardFs(t.fs, guard) }

// SetWriteGuard makes the tool ask guard before it saves a file.
func (t *AppendFileTool) SetWriteGuard(guard WriteGuard) { t.fs = guardFs(t.fs, guard) }

// opensAnyPath reports whether files are not limited to some folders. The limits refuse
// a path on another computer by its text, without looking it up.
func opensAnyPath(files fileSystem) bool {
	if guarded, ok := files.(*guardedFs); ok {
		files = guarded.fileSystem
	}
	_, ok := files.(*hostFs)
	return ok
}

// OpensAnyPath reports whether the tool is not limited to some folders.
func (t *ReadFileTool) OpensAnyPath() bool      { return opensAnyPath(t.fs) }
func (t *ReadFileLinesTool) OpensAnyPath() bool { return opensAnyPath(t.fs) }
func (t *ListDirTool) OpensAnyPath() bool       { return opensAnyPath(t.fs) }
func (t *WriteFileTool) OpensAnyPath() bool     { return opensAnyPath(t.fs) }
func (t *EditFileTool) OpensAnyPath() bool      { return opensAnyPath(t.fs) }
func (t *AppendFileTool) OpensAnyPath() bool    { return opensAnyPath(t.fs) }
func (t *LoadImageTool) OpensAnyPath() bool     { return !t.restrict }
func (t *SendFileTool) OpensAnyPath() bool      { return !t.restrict }

// target is the file that a write to path would change, before links are resolved.
func target(files fileSystem, args map[string]any) string {
	path, _ := args["path"].(string)
	if guarded, ok := files.(*guardedFs); ok && guarded.workspace != "" && !filepath.IsAbs(path) {
		return filepath.Join(guarded.workspace, path)
	}
	if absolute, err := filepath.Abs(path); err == nil {
		return absolute
	}
	return path
}

// Target returns the file that a call would change.
func (t *WriteFileTool) Target(args map[string]any) string { return target(t.fs, args) }

// Target returns the file that a call would change.
func (t *EditFileTool) Target(args map[string]any) string { return target(t.fs, args) }

// Target returns the file that a call would change.
func (t *AppendFileTool) Target(args map[string]any) string { return target(t.fs, args) }

// IsSameFile reports whether path names the file target, also through a link, a
// short Windows name, other letter case or a trailing dot. Neither has to exist.
func IsSameFile(path, target string) bool {
	if sameExistingOrNamed(path, target) {
		return true
	}
	// ".." behind a link depends on who resolves it, so the tidy form counts too.
	absolute, err := filepath.Abs(path)
	return err == nil && sameExistingOrNamed(absolute, target)
}

func sameExistingOrNamed(path, target string) bool {
	pathInfo, pathErr := os.Stat(path)
	targetInfo, targetErr := os.Stat(target)
	if pathErr == nil && targetErr == nil {
		return os.SameFile(pathInfo, targetInfo)
	}
	parent, targetParent := filepath.Dir(path), filepath.Dir(target)
	if !sameFileName(filepath.Base(path), filepath.Base(target)) {
		return false
	}
	if parent == path || targetParent == target {
		return parent == targetParent
	}
	return sameExistingOrNamed(parent, targetParent)
}

func sameFileName(a, b string) bool {
	switch runtime.GOOS {
	case "windows":
		tidy := func(name string) string {
			name, _, _ = strings.Cut(name, ":") // alternate data stream
			return strings.TrimRight(name, " .")
		}
		return strings.EqualFold(tidy(a), tidy(b))
	case "darwin":
		return strings.EqualFold(a, b)
	default:
		return a == b
	}
}
