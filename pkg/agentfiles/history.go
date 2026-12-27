package agentfiles

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sipeed/picoclaw/pkg/filelock"
	"github.com/sipeed/picoclaw/pkg/fileutil"
	"github.com/sipeed/picoclaw/pkg/routing"
	fstools "github.com/sipeed/picoclaw/pkg/tools/fs"
)

const (
	// MaxSize is the largest file that is kept and shown.
	MaxSize = 2 << 20
	// KeptVersions is how many versions a file keeps of the agents, and again of the user.
	KeptVersions = 20

	indexName      = "index.json"
	writtenByAgent = "agent"
)

// lockPatience is a variable for the tests.
var lockPatience = 10 * time.Second

var (
	ErrTooLarge = errors.New("agent file exceeds the size limit")
	ErrNotText  = errors.New("agent file is not valid UTF-8 text")
	// ErrNoVersion means that the history does not have a version (any more).
	ErrNoVersion = errors.New("this version is not in the history")
	// ErrBusy means that someone else did not finish a change in time.
	ErrBusy = errors.New("another change of the memory, agent files or skills is still running. Try again")

	revisionPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

// Lock keeps everyone else, also in other processes, from changing one of the files. It
// covers reading, changing and saving, and ends with the process that holds it.
func (l Layout) Lock(ctx context.Context) (unlock func(), err error) {
	waitCtx, cancel := context.WithTimeout(ctx, lockPatience)
	defer cancel()
	lock, err := filelock.Wait(waitCtx, filepath.Join(l.Home, "backups", "agent-files.lock"), false)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return nil, ErrBusy
	}
	if err != nil {
		return nil, err
	}
	return lock.Unlock, nil
}

// Revision names a content.
func Revision(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// CheckContent returns ErrTooLarge or ErrNotText for content that cannot be kept.
func CheckContent(data []byte) error {
	if len(data) > MaxSize {
		return ErrTooLarge
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return ErrNotText
	}
	return nil
}

// Version is an earlier content of a file.
type Version struct {
	Revision  string
	Size      int64
	CreatedAt time.Time
	// ByAgent is set for what an agent had written. Everything else counts as written by
	// the user, also versions from before 0.1.74.
	ByAgent bool

	path string
}

// index is stored next to the versions. Older PicoClaw versions do not know it and ignore it.
type index struct {
	// File is the ID, because the name of the folder does not tell the path in a skill.
	File string `json:"file"`
	// AgentRevision is the content that an agent saved last.
	AgentRevision string `json:"agent_revision,omitempty"`
	// Sources has the file names of versions that an agent had written.
	Sources map[string]string `json:"sources,omitempty"`
	// OwnLines are the revisions of the lines that PicoClaw itself added to a daily note.
	OwnLines []string `json:"own_lines,omitempty"`
}

func (l Layout) backups() string { return filepath.Join(l.Home, "backups") }

func safeName(value string) string {
	return strings.NewReplacer(":", "-", "/", "-", "\\", "-").Replace(value)
}

func (l Layout) ownerDir(owner string) string {
	dir := filepath.Join(l.backups(), "agent-files")
	if owner != "" {
		dir = filepath.Join(dir, safeName(owner))
	}
	return dir
}

func (l Layout) historyDir(file File) string {
	name := safeName(file.ID)
	if file.IsSkillFile() {
		// The path in the ID can be longer than a file name may be.
		name = "skill-file-" + Revision([]byte(file.ID))[:24]
	}
	return filepath.Join(l.ownerDir(file.Owner), name)
}

// olderDirs are the folders in which versions before 0.1.74 kept the same file: skills had
// two histories, and a file that agents share had one for each of them.
func (l Layout) olderDirs(file File) []string {
	var dirs []string
	workspace := ""
	for _, root := range l.roots() {
		if root.owner == file.Owner {
			workspace = root.workspace
		}
	}
	if file.Owner == routing.DefaultAgentID {
		dirs = append(dirs, filepath.Join(l.ownerDir(""), safeName(file.ID)))
	}
	skill, isSkill := strings.CutPrefix(file.ID, skillPrefix+sourceWorkspace+":")
	for _, agent := range l.Agents {
		if agent.ID == file.Owner {
			continue
		}
		if fstools.IsSameFile(agent.Workspace, workspace) {
			dirs = append(dirs, filepath.Join(l.ownerDir(agent.ID), safeName(file.ID)))
		}
		if isSkill && file.Owner == "" {
			dirs = append(dirs, filepath.Join(l.ownerDir(agent.ID), safeName(skillPrefix+"shared:"+skill)))
		}
	}
	if isSkill && file.Owner == "" {
		dirs = append(dirs, filepath.Join(l.backups(), "skills", safeName(sourceWorkspace+":"+skill)))
	}
	return dirs
}

func versionsIn(dir string) ([]Version, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	sources := readIndex(dir).Sources
	var versions []Version
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), ".md")
		if entry.IsDir() || !ok {
			continue
		}
		stamp, revision, _ := strings.Cut(name, "-")
		nanos, err := strconv.ParseInt(strings.TrimLeft(stamp, "0"), 10, 64)
		if err != nil || !revisionPattern.MatchString(revision) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		versions = append(versions, Version{
			Revision: revision, Size: info.Size(), CreatedAt: time.Unix(0, nanos),
			ByAgent: sources[entry.Name()] == writtenByAgent, path: filepath.Join(dir, entry.Name()),
		})
	}
	sortVersions(versions)
	return versions, nil
}

func sortVersions(versions []Version) {
	sort.SliceStable(versions, func(i, j int) bool { return versions[i].CreatedAt.After(versions[j].CreatedAt) })
}

// Versions returns the history of a file, newest first. The same content comes once.
func (l Layout) Versions(file File) ([]Version, error) {
	all, err := versionsIn(l.historyDir(file))
	if err != nil {
		return nil, err
	}
	for _, dir := range l.olderDirs(file) {
		older, err := versionsIn(dir)
		if err != nil {
			return nil, err
		}
		all = append(all, older...)
	}
	sortVersions(all)
	seen := make(map[string]bool, len(all))
	return slices.DeleteFunc(all, func(v Version) bool {
		again := seen[v.Revision]
		seen[v.Revision] = true
		return again
	}), nil
}

// Version returns the content of a version.
func (l Layout) Version(file File, revision string) ([]byte, Version, error) {
	versions, err := l.Versions(file)
	if err != nil {
		return nil, Version{}, err
	}
	for _, version := range versions {
		if version.Revision != revision {
			continue
		}
		data, err := os.ReadFile(version.path)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err == nil {
			err = CheckContent(data)
		}
		return data, version, err
	}
	return nil, Version{}, ErrNoVersion
}

// Kept is a version that was just stored.
type Kept struct {
	layout Layout
	file   File
	path   string
	before string // its former name, when the history had the content already
	index  index
}

// Keep stores the current content of a file before it is replaced. The caller holds the
// lock, and calls Done when the file was replaced or Cancel when it was not.
func (l Layout) Keep(file File, content []byte) (*Kept, error) {
	if err := CheckContent(content); err != nil {
		return nil, err
	}
	dir := l.historyDir(file)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	revision := Revision(content)
	idx := readIndex(dir)
	kept := &Kept{layout: l, file: file, index: idx.clone()}
	byAgent := idx.AgentRevision == revision
	name := fmt.Sprintf("%020d-%s.md", time.Now().UnixNano(), revision)
	kept.path = filepath.Join(dir, name)

	versions, err := versionsIn(dir)
	if err != nil {
		return nil, err
	}
	for _, version := range versions {
		if version.Revision == revision {
			// It gets a new date. With the old one it would be the next to go.
			kept.before = version.path
			byAgent = byAgent && version.ByAgent
			break
		}
	}
	if kept.before != "" {
		err = os.Rename(kept.before, kept.path)
	} else {
		err = fileutil.WriteFileAtomic(kept.path, content, 0o600)
	}
	if err != nil {
		return nil, err
	}
	if kept.before != "" {
		delete(idx.Sources, filepath.Base(kept.before))
	}
	if byAgent {
		if idx.Sources == nil {
			idx.Sources = make(map[string]string)
		}
		idx.Sources[name] = writtenByAgent
	}
	if err := idx.save(dir, file); err != nil {
		kept.Cancel()
		return nil, err
	}
	return kept, nil
}

// Cancel puts the history back.
func (k *Kept) Cancel() {
	if k == nil {
		return
	}
	if k.before != "" {
		_ = os.Rename(k.path, k.before)
	} else {
		_ = os.Remove(k.path)
	}
	_ = k.index.save(filepath.Dir(k.path), k.file)
}

// Done removes the oldest versions. Those of the agents do not push out those of the user.
func (k *Kept) Done() {
	if k == nil {
		return
	}
	dir := filepath.Dir(k.path)
	versions, err := versionsIn(dir)
	if err != nil {
		return
	}
	idx := readIndex(dir)
	count := map[bool]int{}
	for _, version := range versions {
		if count[version.ByAgent]++; count[version.ByAgent] > KeptVersions {
			_ = os.Remove(version.path)
			delete(idx.Sources, filepath.Base(version.path))
		}
	}
	_ = idx.save(dir, k.file)
}

// Forget removes versions with these revisions.
func (l Layout) Forget(file File, revisions map[string]bool) error {
	dirs := append([]string{l.historyDir(file)}, l.olderDirs(file)...)
	var failed error
	for _, dir := range dirs {
		versions, err := versionsIn(dir)
		failed = errors.Join(failed, err)
		for _, version := range versions {
			if revisions[version.Revision] {
				failed = errors.Join(failed, os.Remove(version.path))
			}
		}
	}
	return failed
}

// writtenBy remembers who saved the current content: an agent, or with an empty revision
// the user.
func (l Layout) writtenBy(file File, agentRevision string) error {
	dir := l.historyDir(file)
	idx := readIndex(dir)
	if idx.AgentRevision == agentRevision {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	idx.AgentRevision = agentRevision
	return idx.save(dir, file)
}

// SavedByUser is called after the user saved a file, so that its content is kept as a
// version of the user when an agent replaces it.
func (l Layout) SavedByUser(file File) error { return l.writtenBy(file, "") }

// maxOwnLines is more than a full daily note has.
const maxOwnLines = 1000

// AddedLine is called after PicoClaw itself added a line to the end of a file. Such lines
// do not keep the user from undoing an earlier change.
func (l Layout) AddedLine(file File, line string, before, after []byte) error {
	dir := l.historyDir(file)
	idx := readIndex(dir)
	idx.OwnLines = append(idx.OwnLines, Revision([]byte(line)))
	if extra := len(idx.OwnLines) - maxOwnLines; extra > 0 {
		idx.OwnLines = idx.OwnLines[extra:]
	}
	if len(before) > 0 && idx.AgentRevision == Revision(before) {
		idx.AgentRevision = Revision(after)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return idx.save(dir, file)
}

// ownLinesAfter returns what follows the content with this revision, when that is nothing
// but lines that PicoClaw added.
func (l Layout) ownLinesAfter(file File, revision string, current []byte) ([]byte, bool) {
	own := make(map[string]bool)
	for _, line := range readIndex(l.historyDir(file)).OwnLines {
		own[line] = true
	}
	rest := current
	for {
		at := bytes.LastIndexByte(rest, '\n')
		if at < 0 || !own[Revision(rest[at+1:])] {
			return nil, false
		}
		if rest = rest[:at]; Revision(rest) == revision {
			return current[at:], true
		}
	}
}

// SkillFiles returns the files of skills, other than SKILL.md, that have a history.
func (l Layout) SkillFiles(owner string) []File {
	return l.withHistory(owner, skillFilePrefix)
}

// DeletedFiles returns the daily notes and skills that have a history but are gone.
func (l Layout) DeletedFiles(owner string) []File {
	return slices.DeleteFunc(append(l.withHistory(owner, dailyPrefix), l.withHistory(owner, skillPrefix)...),
		func(file File) bool { return exists(file.Path) })
}

func (l Layout) withHistory(owner, prefix string) []File {
	dir := l.ownerDir(owner)
	entries, _ := os.ReadDir(dir)
	var files []File
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := readIndex(filepath.Join(dir, entry.Name())).File
		if !strings.HasPrefix(id, prefix) {
			continue
		}
		file, err := l.File(owner, id)
		if err != nil {
			continue
		}
		if versions, err := l.Versions(file); err == nil && len(versions) > 0 {
			files = append(files, file)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Rel < files[j].Rel })
	return files
}

func readIndex(dir string) index {
	var idx index
	if data, err := os.ReadFile(filepath.Join(dir, indexName)); err == nil {
		_ = json.Unmarshal(data, &idx)
	}
	return idx
}

func (i index) clone() index {
	sources := make(map[string]string, len(i.Sources))
	for name, source := range i.Sources {
		sources[name] = source
	}
	i.Sources = sources
	return i
}

func (i index) save(dir string, file File) error {
	i.File = file.ID
	data, err := json.Marshal(i)
	if err != nil {
		return err
	}
	return fileutil.WriteFileAtomic(filepath.Join(dir, indexName), data, 0o600)
}

// ForgetAgent deletes the versions of a deleted agent, and the copies that importing a
// profile made of its files.
func (l Layout) ForgetAgent(ctx context.Context, id string) error {
	if strings.Trim(safeName(id), ". ") == "" {
		return nil
	}
	unlock, err := l.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	failed := os.RemoveAll(filepath.Join(l.backups(), "agent-imports", safeName(id)))

	// Files in this folder belong to the default workspace: an agent can have the name of
	// one of its files, such as "memory".
	dir := l.ownerDir(id)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		failed = errors.Join(failed, err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			failed = errors.Join(failed, os.RemoveAll(filepath.Join(dir, entry.Name())))
		}
	}
	_ = os.Remove(dir) // only when it is empty
	return failed
}
