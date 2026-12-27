package agent

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/tools"
)

var errIncognitoMemory = errors.New("not saved: this is an incognito chat, so nothing can be saved to memory or " +
	"daily notes. Tell the user; do not try another way or another file")

// newChangeKeeper returns what the file tools of an agent call for every change.
func newChangeKeeper(cfg *config.Config, workspace string) tools.ChangeKeeper {
	workspaces := allWorkspaces(cfg, workspace)
	return func(ctx context.Context, path string, change func() error) error {
		if tools.ToolIncognito(ctx) && isMemoryPath(workspaces, path) {
			return errIncognitoMemory
		}
		return change()
	}
}

// isMemoryPath reports whether path is in the memory folder of one of the workspaces, also
// when it leads there through a link.
func isMemoryPath(workspaces []string, path string) bool {
	paths := []string{path}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		paths = append(paths, resolved)
	}
	for _, workspace := range workspaces {
		folder := filepath.Join(workspace, "memory")
		for _, path := range paths {
			if isInside(path, folder) || tools.IsSameFile(path, filepath.Join(folder, "MEMORY.md")) {
				return true
			}
		}
	}
	return false
}
