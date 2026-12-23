//go:build mipsle || netbsd || (freebsd && arm)

package sessionpurge

import "context"

// There is no search database on these platforms.
func purgeDatabase(context.Context, string, func(key string) bool) (int, error) { return 0, nil }
