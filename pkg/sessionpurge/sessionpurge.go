// Package sessionpurge deletes stored chats: their files in the sessions folders of the
// agents and their copy in the search database. Deleting a chat, deleting an agent and
// removing old runs of a scheduled task all go through Delete.
package sessionpurge

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/agentfiles"
	"github.com/sipeed/picoclaw/pkg/memory"
	"github.com/sipeed/picoclaw/pkg/routing"
	"github.com/sipeed/picoclaw/pkg/session"
)

const (
	metaSuffix  = ".meta.json"
	jsonlSuffix = ".jsonl"
	// legacySuffix is the format of versions before the JSONL files.
	legacySuffix = ".json"
	// migratedSuffix is the copy that stays when a legacy file was converted.
	migratedSuffix = ".json.migrated"
)

// Session is one stored chat of one agent.
type Session struct {
	Dir  string
	Base string // file name without its suffix
	// Meta is empty when the session has no metadata file.
	Meta  memory.SessionMeta
	Files []string
	// Unreadable is set when the metadata exists but its content is unknown.
	Unreadable bool
}

// AgentID is the agent that owns the chat, or empty when it was not saved.
func (s Session) AgentID() string {
	var scope session.SessionScope
	if len(s.Meta.Scope) > 0 && json.Unmarshal(s.Meta.Scope, &scope) == nil && strings.TrimSpace(scope.AgentID) != "" {
		return routing.NormalizeAgentID(scope.AgentID)
	}
	if parsed := session.ParseLegacyAgentSessionKey(s.Meta.Key); parsed != nil {
		return routing.NormalizeAgentID(parsed.AgentID)
	}
	return ""
}

// HasKeyPrefix reports whether the session key starts with prefix.
func (s Session) HasKeyPrefix(prefix string) bool {
	if s.Meta.Key != "" {
		return strings.HasPrefix(s.Meta.Key, prefix)
	}
	return strings.HasPrefix(s.Base, memory.SanitizeKey(prefix))
}

func (s Session) id() string { return s.Dir + string(filepath.Separator) + s.Base }

// names reports whether the database could keep the chat under this session key.
func (s Session) names(key string) bool { return s.isKey(key) || s.hasAlias(key) }

// Windows does not tell file names apart by case.
func (s Session) isKey(key string) bool {
	return key == s.Meta.Key || strings.EqualFold(memory.SanitizeKey(key), s.Base)
}

func (s Session) hasAlias(key string) bool {
	for _, alias := range s.Meta.Aliases {
		if alias == key {
			return true
		}
	}
	return false
}

// Listing is the content of some sessions folders.
type Listing struct {
	Sessions []Session
	// Problems are folders and files that could not be read.
	Problems []string
}

// List reads the sessions folders. A folder that does not exist is empty.
func List(dirs []string) Listing {
	var listing Listing
	seen := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		dir = filepath.Clean(dir)
		if seen[dir] {
			continue
		}
		seen[dir] = true
		listing.add(dir)
	}
	return listing
}

func (l *Listing) add(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !os.IsNotExist(err) {
			l.Problems = append(l.Problems, dir)
		}
		return
	}
	index := make(map[string]int)
	// The changes belong to a chat, but are none without it. A version before 0.1.74
	// leaves them behind when it deletes the chat.
	changes := make(map[string]string)
	defer func() {
		for base, path := range changes {
			if at, ok := index[base]; ok {
				l.Sessions[at].Files = append(l.Sessions[at].Files, path)
			}
		}
	}()
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		path := filepath.Join(dir, name)
		if base, ok := strings.CutSuffix(name, agentfiles.ChangesSuffix); ok {
			changes[base] = path
			continue
		}
		var base, suffix string
		for _, candidate := range []string{metaSuffix, jsonlSuffix, migratedSuffix, legacySuffix} {
			if trimmed, ok := strings.CutSuffix(name, candidate); ok {
				base, suffix = trimmed, candidate
				break
			}
		}
		if base == "" {
			continue
		}
		at, ok := index[base]
		if !ok {
			at = len(l.Sessions)
			index[base] = at
			l.Sessions = append(l.Sessions, Session{Dir: dir, Base: base})
		}
		current := &l.Sessions[at]
		current.Files = append(current.Files, path)
		if suffix == jsonlSuffix || (suffix != metaSuffix && current.Meta.Key != "") {
			continue
		}
		// The old format has the key under the same name.
		var meta memory.SessionMeta
		data, err := os.ReadFile(path)
		if err == nil {
			if suffix != metaSuffix {
				var legacy struct {
					Key string `json:"key"`
				}
				err = json.Unmarshal(data, &legacy)
				meta.Key = legacy.Key
			} else {
				err = json.Unmarshal(data, &meta)
			}
		}
		if err != nil {
			current.Unreadable = true
			l.Problems = append(l.Problems, path)
			continue
		}
		current.Meta = meta
	}
}

// Result says how much was removed.
type Result struct {
	Chats    int `json:"chats"`
	Messages int `json:"messages"` // messages in the search database
}

// Delete removes chats for good. dirs are the sessions folders of all agents: one
// database can hold the chats of several agents, and chats that stay must keep theirs.
//
// The database comes first. When something fails, the files that are left still show the
// chat in the list, so it can be deleted again.
func Delete(ctx context.Context, dirs []string, doomed []Session) (Result, error) {
	return remove(ctx, dirs, doomed, true)
}

// Prune is Delete for regular housekeeping. It is much cheaper, but fragments of three
// letters can stay in the search index until the next Delete.
func Prune(ctx context.Context, dirs []string, doomed []Session) (Result, error) {
	return remove(ctx, dirs, doomed, false)
}

func remove(ctx context.Context, dirs []string, doomed []Session, clean bool) (Result, error) {
	var result Result
	if len(doomed) == 0 {
		return result, nil
	}
	gone := make(map[string]bool, len(doomed))
	unique := make([]Session, 0, len(doomed))
	for _, s := range doomed {
		if !gone[s.id()] {
			gone[s.id()] = true
			unique = append(unique, s)
		}
	}
	doomed = unique
	choose := func(keys []string) ([]string, error) {
		var staying []Session
		unknownAliases := false
		for _, s := range List(dirs).Sessions {
			if !gone[s.id()] {
				staying = append(staying, s)
				unknownAliases = unknownAliases || s.Unreadable
			}
		}
		var chosen []string
		for _, key := range keys {
			// Only its own key is certain while another chat may use the same alias.
			certain := anySession(doomed, func(s Session) bool { return s.isKey(key) })
			alias := !unknownAliases && !memory.IsMainSessionAlias(key) &&
				anySession(doomed, func(s Session) bool {
					return s.hasAlias(key) && !session.IsCronRun(s.Meta.Key)
				})
			if (certain || alias) && !anySession(staying, func(s Session) bool { return s.names(key) }) {
				chosen = append(chosen, key)
			}
		}
		return chosen, nil
	}
	for _, dir := range uniqueDirs(dirs, doomed) {
		messages, err := purgeDatabase(ctx, dir, choose, clean)
		if err != nil {
			return result, err
		}
		result.Messages += messages
	}

	for _, s := range doomed {
		// The metadata goes last, because it holds the chat together.
		for _, last := range []bool{false, true} {
			for _, path := range s.Files {
				if strings.HasSuffix(path, metaSuffix) != last {
					continue
				}
				if err := removeFile(ctx, path); err != nil {
					return result, fmt.Errorf("delete chat file: %w", err)
				}
			}
		}
		result.Chats++
	}
	return result, nil
}

func anySession(sessions []Session, match func(Session) bool) bool {
	for _, s := range sessions {
		if match(s) {
			return true
		}
	}
	return false
}

func uniqueDirs(dirs []string, sessions []Session) []string {
	seen := make(map[string]bool)
	var all []string
	add := func(dir string) {
		dir = filepath.Clean(dir)
		if !seen[dir] {
			seen[dir] = true
			all = append(all, dir)
		}
	}
	for _, dir := range dirs {
		add(dir)
	}
	for _, s := range sessions {
		add(s.Dir)
	}
	return all
}

// removeFile waits a moment when another process has the file open, which blocks
// deleting on Windows.
func removeFile(ctx context.Context, path string) error {
	var err error
	for range 20 {
		if err = os.Remove(path); err == nil || os.IsNotExist(err) {
			return nil
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(50 * time.Millisecond):
		}
	}
	return err
}
