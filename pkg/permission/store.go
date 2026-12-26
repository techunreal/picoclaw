package permission

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/fileutil"
	"github.com/sipeed/picoclaw/pkg/logger"
)

// FileName is the file with the mode and the allowed commands, in PicoClaw's folder. It
// is no part of config.json, because a change there needs a restart, and no part of
// backups: a permission is for this computer.
const FileName = "permissions.json"

// AllowedCommand always runs without a question: exactly this text, for this agent, in
// this folder.
type AllowedCommand struct {
	ID        string `json:"id"`
	AgentID   string `json:"agent_id"`
	Folder    string `json:"folder"`
	Command   string `json:"command"`
	CreatedAt int64  `json:"created_at"`
}

type storeFile struct {
	Mode     Mode             `json:"mode"`
	Commands []AllowedCommand `json:"commands,omitempty"`
}

// Store has what the user set for good. Without a path it lives in memory.
type Store struct {
	mu   sync.RWMutex
	path string
	data storeFile
}

// NewStore reads the file. A missing or broken one means the Normal mode without allowed
// commands.
func NewStore(path string) *Store {
	s := &Store{path: path, data: storeFile{Mode: Normal}}
	if path == "" {
		return s
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s
	}
	var data storeFile
	if err == nil {
		err = json.Unmarshal(raw, &data)
	}
	if err != nil {
		logger.ErrorCF("permission", "Could not read the permissions; the Normal mode is used",
			map[string]any{"error": err.Error()})
		return s
	}
	data.Mode, _ = ParseMode(string(data.Mode))
	s.data = data
	return s
}

func (s *Store) Mode() Mode {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.Mode
}

func (s *Store) SetMode(mode Mode) error {
	return s.change(func(data *storeFile) { data.Mode = mode })
}

func (s *Store) Commands() []AllowedCommand {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.data.Commands)
}

func (s *Store) IsAllowed(agentID, folder, command string) bool {
	return slices.ContainsFunc(s.Commands(), func(c AllowedCommand) bool {
		return c.AgentID == agentID && c.Folder == folder && c.Command == command
	})
}

func (s *Store) Allow(agentID, folder, command string) error {
	if s.IsAllowed(agentID, folder, command) {
		return nil
	}
	return s.change(func(data *storeFile) {
		data.Commands = append(data.Commands, AllowedCommand{
			ID: newID(), AgentID: agentID, Folder: folder, Command: command, CreatedAt: time.Now().UnixMilli(),
		})
	})
}

// Remove takes an allowed command back. Removing it twice is no error.
func (s *Store) Remove(id string) error {
	return s.change(func(data *storeFile) {
		data.Commands = slices.DeleteFunc(data.Commands, func(c AllowedCommand) bool { return c.ID == id })
	})
}

// change keeps the old state when the file cannot be written.
func (s *Store) change(apply func(*storeFile)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := storeFile{Mode: s.data.Mode, Commands: slices.Clone(s.data.Commands)}
	apply(&next)
	if s.path != "" {
		raw, err := json.MarshalIndent(next, "", "  ")
		if err != nil {
			return err
		}
		if err := fileutil.WriteFileAtomic(s.path, raw, 0o600); err != nil {
			return err
		}
	}
	s.data = next
	return nil
}

func newID() string {
	random := make([]byte, 8)
	_, _ = rand.Read(random)
	return hex.EncodeToString(random)
}
