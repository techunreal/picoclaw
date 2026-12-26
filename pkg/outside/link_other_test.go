//go:build !windows

package outside

import "os"

func linkFolder(target, link string) error { return os.Symlink(target, link) }
