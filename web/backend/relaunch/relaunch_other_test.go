//go:build !windows

package relaunch

func runPlatformRole(string, string) bool { return false }

func insideJob() bool { return false }
