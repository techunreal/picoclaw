//go:build !mipsle && !netbsd && !(freebsd && arm)

package sessionpurge

import (
	"context"
	"os"
	"path/filepath"

	"github.com/sipeed/picoclaw/pkg/seahorse"
)

func purgeDatabase(ctx context.Context, dir string, choose func(keys []string) ([]string, error), clean bool) (int, error) {
	purge := seahorse.PruneConversations
	if clean {
		purge = seahorse.PurgeConversations
	}
	result, err := purge(ctx, filepath.Join(dir, seahorse.DatabaseFile), choose)
	return result.Messages, err
}

func readDatabase(ctx context.Context, dir string) (databaseStats, error) {
	stats, err := seahorse.ReadStats(ctx, filepath.Join(dir, seahorse.DatabaseFile))
	return databaseStats{bytes: stats.Bytes, freeBytes: stats.FreeBytes, messages: stats.Messages}, err
}

func shrinkDatabase(ctx context.Context, dir string) error {
	path := filepath.Join(dir, seahorse.DatabaseFile)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	}
	return seahorse.Shrink(ctx, path)
}
