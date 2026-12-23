//go:build !mipsle && !netbsd && !(freebsd && arm)

package sessionpurge

import (
	"context"
	"path/filepath"

	"github.com/sipeed/picoclaw/pkg/seahorse"
)

func purgeDatabase(ctx context.Context, dir string, doomed func(key string) bool) (int, error) {
	result, err := seahorse.PurgeConversations(ctx, filepath.Join(dir, seahorse.DatabaseFile), doomed)
	return result.Messages, err
}
