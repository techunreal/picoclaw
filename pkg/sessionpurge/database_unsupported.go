//go:build mipsle || netbsd || (freebsd && arm)

package sessionpurge

import "context"

// There is no search database on these platforms.

func purgeDatabase(context.Context, string, func(keys []string) ([]string, error), bool) (int, error) {
	return 0, nil
}

func readDatabase(context.Context, string) (databaseStats, error) { return databaseStats{}, nil }

func shrinkDatabase(context.Context, string) error { return nil }
