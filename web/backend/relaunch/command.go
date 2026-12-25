// Package relaunch replaces a running launcher with a new one that has the same
// options, environment and folder, and makes sure that one of them keeps running.
package relaunch

import (
	"os"
	"strings"
)

// The running launcher tells its successor through these where to report.
const (
	envAddress = "PICOCLAW_RELAUNCH_ADDRESS"
	envToken   = "PICOCLAW_RELAUNCH_TOKEN"
	envPort    = "PICOCLAW_RELAUNCH_PORT"
)

// Command is everything a new launcher takes over from this one.
type Command struct {
	Exe  string
	Args []string // without the program itself
	Dir  string
	Env  []string
	// Console gives the new launcher a console window of its own.
	Console bool
}

// SameCommand describes a launcher started exactly like this process.
func SameCommand(console bool) (Command, error) {
	exe, err := os.Executable()
	if err != nil {
		return Command{}, err
	}
	dir, err := os.Getwd()
	if err != nil {
		return Command{}, err
	}
	return Command{
		Exe:     exe,
		Args:    append([]string(nil), os.Args[1:]...),
		Dir:     dir,
		Env:     withoutRelaunchVariables(os.Environ()),
		Console: console,
	}, nil
}

func withoutRelaunchVariables(env []string) []string {
	kept := make([]string, 0, len(env)+3)
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(name) {
		case envAddress, envToken, envPort:
			continue
		}
		kept = append(kept, entry)
	}
	return kept
}
