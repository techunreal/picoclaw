// Package agentfiles knows the files that make up the agents: memory, daily notes, AGENT.md
// and the like, and skills. It keeps their earlier versions, which the Files page and the
// chat offer, and the list of what an agent changed in an answer.
//
// The launcher and the gateway both change these files. Whoever reads one to change it has
// to hold Lock until the new content is saved.
package agentfiles

import (
	"encoding/base64"
	"errors"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	fstools "github.com/sipeed/picoclaw/pkg/tools/fs"
)

// Agent is an agent and its workspace.
type Agent struct {
	ID        string
	Workspace string
}

// Layout has the folders of all agents. Main is the default workspace, whose files have no
// owner in a File; its skills are shared by all agents.
type Layout struct {
	Home   string
	Main   string
	Agents []Agent
}

// File is one of the files. Owner and ID name it for good, also when it does not exist.
type File struct {
	Owner string // ID of the agent, empty for the default workspace
	ID    string
	Path  string
	// Rel is the path in the workspace, with slashes.
	Rel string
}

// staticFiles maps IDs to paths in a workspace.
var staticFiles = []struct{ id, rel string }{
	{"agent", "AGENT.md"},
	{"agents", "AGENTS.md"},
	{"soul", "SOUL.md"},
	{"user", "USER.md"},
	{"identity", "IDENTITY.md"},
	{"memory", "memory/MEMORY.md"},
	{"heartbeat", "HEARTBEAT.md"},
}

const (
	dailyPrefix     = "daily:"
	skillPrefix     = "skill:"
	skillFilePrefix = "skill-file:"
	skillFileName   = "SKILL.md"

	sourceWorkspace = "workspace"
	sourceGlobal    = "global"
)

var (
	// ErrUnknownFile means that an ID names none of the files.
	ErrUnknownFile = errors.New("unknown agent file")

	monthPattern    = regexp.MustCompile(`^[0-9]{6}$`)
	dayPattern      = regexp.MustCompile(`^[0-9]{8}$`)
	skillDirPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

// root is a folder in which files are looked for.
type root struct {
	owner, workspace string
}

func (l Layout) roots() []root {
	roots := []root{{"", l.Main}}
	for _, agent := range l.Agents {
		shared := false
		for _, known := range roots {
			shared = shared || fstools.IsSameFile(known.workspace, agent.Workspace)
		}
		if !shared {
			roots = append(roots, root{agent.ID, agent.Workspace})
		}
	}
	return roots
}

// Owner returns the owner of the files in a workspace.
func (l Layout) Owner(workspace string) string {
	for _, root := range l.roots() {
		if fstools.IsSameFile(root.workspace, workspace) {
			return root.owner
		}
	}
	return ""
}

// Find tells which of the files path names, also through a link, a short Windows name or
// other letter case. A file that two agents share has one owner.
func (l Layout) Find(path string) (File, bool) {
	paths := []string{realPath(path), path}
	for _, root := range l.roots() {
		for _, static := range staticFiles {
			full := filepath.Join(root.workspace, filepath.FromSlash(static.rel))
			if fstools.IsSameFile(path, full) {
				return File{root.owner, static.id, full, static.rel}, true
			}
		}
		for _, path := range paths {
			parts := partsBelow(path, filepath.Join(root.workspace, "memory"))
			if len(parts) == 2 && monthPattern.MatchString(parts[0]) {
				day := strings.TrimSuffix(strings.ToLower(parts[1]), ".md")
				if file, err := l.File(root.owner, dailyPrefix+day); err == nil && strings.HasPrefix(day, parts[0]) {
					return file, true
				}
			}
			if id := skillFileID(sourceWorkspace, partsBelow(path, filepath.Join(root.workspace, "skills"))); id != "" {
				if file, err := l.File(root.owner, id); err == nil {
					return file, true
				}
			}
		}
	}
	for _, path := range paths {
		if id := skillFileID(sourceGlobal, partsBelow(path, filepath.Join(l.Home, "skills"))); id != "" {
			if file, err := l.File("", id); err == nil {
				return file, true
			}
		}
	}
	return File{}, false
}

func skillFileID(source string, parts []string) string {
	if len(parts) < 2 {
		return "" // next to the skills, not in one
	}
	for _, part := range parts {
		if strings.EqualFold(part, ".git") {
			return ""
		}
	}
	if len(parts) == 2 && sameName(parts[1], skillFileName) && skillDirPattern.MatchString(parts[0]) {
		return skillPrefix + source + ":" + parts[0]
	}
	return skillFilePrefix + source + ":" + base64.RawURLEncoding.EncodeToString([]byte(strings.Join(parts, "/")))
}

// File returns the file that an ID names. IDs come from the web page, so none of them can
// lead out of its folder.
func (l Layout) File(owner, id string) (File, error) {
	workspace := ""
	for _, root := range l.roots() {
		if root.owner == owner {
			workspace = root.workspace
		}
	}
	if workspace == "" {
		return File{}, ErrUnknownFile
	}
	file := func(rel string) (File, error) {
		return File{owner, id, filepath.Join(workspace, filepath.FromSlash(rel)), rel}, nil
	}
	for _, static := range staticFiles {
		if static.id == id {
			return file(static.rel)
		}
	}
	if day, ok := strings.CutPrefix(id, dailyPrefix); ok {
		if _, err := time.Parse("20060102", day); err != nil || !dayPattern.MatchString(day) {
			return File{}, ErrUnknownFile
		}
		return file(path.Join("memory", day[:6], day+".md"))
	}

	rel := ""
	rest, whole := strings.CutPrefix(id, skillPrefix)
	if !whole {
		var ok bool
		if rest, ok = strings.CutPrefix(id, skillFilePrefix); !ok {
			return File{}, ErrUnknownFile
		}
	}
	source, name, ok := strings.Cut(rest, ":")
	switch {
	case !ok:
		return File{}, ErrUnknownFile
	case whole:
		if !skillDirPattern.MatchString(name) || strings.Contains(name, "..") {
			return File{}, ErrUnknownFile
		}
		rel = name + "/" + skillFileName
	default:
		data, err := base64.RawURLEncoding.DecodeString(name)
		rel = string(data)
		if err != nil || rel != path.Clean(rel) || !filepath.IsLocal(filepath.FromSlash(rel)) ||
			strings.ContainsAny(rel, `\:`) || !strings.Contains(rel, "/") {
			return File{}, ErrUnknownFile
		}
	}
	rel = "skills/" + rel
	switch {
	case source == sourceWorkspace:
		return file(rel)
	case source == sourceGlobal && owner == "":
		return File{owner, id, filepath.Join(l.Home, filepath.FromSlash(rel)), rel}, nil
	}
	return File{}, ErrUnknownFile
}

// IsSkillFile reports whether the file belongs to a skill and is not its SKILL.md.
func (f File) IsSkillFile() bool { return strings.HasPrefix(f.ID, skillFilePrefix) }

// partsBelow returns the names that lead from folder to path, or nil when it is not in there.
func partsBelow(path, folder string) []string {
	var parts []string
	for {
		parent := filepath.Dir(path)
		if parent == path {
			return nil
		}
		parts = append([]string{filepath.Base(path)}, parts...)
		if fstools.IsSameFile(parent, folder) {
			return parts
		}
		path = parent
	}
}

// realPath follows links and gives every existing part its real name.
func realPath(path string) string {
	rest := ""
	for current := path; ; {
		if resolved, err := filepath.EvalSymlinks(current); err == nil {
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return path
		}
		rest = filepath.Join(filepath.Base(current), rest)
		current = parent
	}
}

func sameName(a, b string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
