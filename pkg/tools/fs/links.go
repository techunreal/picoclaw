package fstools

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// maxLinksInPath is far above what real paths need and stops link loops.
const maxLinksInPath = 100

// ResolveLinks returns the place that an absolute path really leads to. Unlike
// filepath.EvalSymlinks it also follows Windows junctions and links whose target
// does not exist yet, and a path may end in parts that do not exist. A link that
// cannot be resolved is an error: nobody can say where it leads.
func ResolveLinks(path string) (string, error) {
	if runtime.GOOS == "windows" {
		path = filepath.Clean(path) // Windows applies ".." before it looks at links
	}
	root, todo := splitRoot(path)
	current := root
	for links := 0; len(todo) > 0; {
		part := todo[0]
		todo = todo[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			current = filepath.Dir(current)
			continue
		}
		next := filepath.Join(current, part)
		info, err := os.Lstat(next)
		if err != nil {
			// Not there, or not a valid name such as "*.go". Go on, because ".."
			// can lead back to something that exists.
			current = next
			continue
		}
		target, isLink, err := readLink(next, info)
		if err != nil {
			return "", fmt.Errorf("cannot resolve the link %s: %w", part, err)
		}
		if !isLink {
			current = next
			continue
		}
		if links++; links > maxLinksInPath {
			return "", fmt.Errorf("cannot resolve the link %s: too many links", part)
		}
		switch targetRoot, targetParts := splitRoot(target); {
		case filepath.IsAbs(target):
			current, todo = targetRoot, append(targetParts, todo...)
		case targetRoot != "": // "\folder" on Windows: the root of the same drive
			current, todo = root, append(targetParts, todo...)
		default:
			todo = append(targetParts, todo...)
		}
	}
	return longPath(current), nil
}

func readLink(path string, info os.FileInfo) (target string, isLink bool, err error) {
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		target, err = os.Readlink(path)
		return target, true, err
	case runtime.GOOS == "windows" && info.Mode()&os.ModeIrregular != 0:
		// Junctions are irregular files for Go, but so are for example files that
		// OneDrive has not downloaded yet, and those lead nowhere else.
		target, err = os.Readlink(path)
		if err != nil && !isNameSurrogate(path) {
			return "", false, nil
		}
		return target, true, err
	}
	return "", false, nil
}

func splitRoot(path string) (root string, parts []string) {
	volume := filepath.VolumeName(path)
	rest := path[len(volume):]
	root = volume
	if rest != "" && os.IsPathSeparator(rest[0]) {
		root += string(filepath.Separator)
	}
	return root, strings.FieldsFunc(rest, func(r rune) bool { return r < 0x80 && os.IsPathSeparator(uint8(r)) })
}

// longPath spells out short Windows names in the part of a path that exists. All
// links are resolved already.
func longPath(path string) string {
	for current := path; ; current = filepath.Dir(current) {
		if long, err := filepath.EvalSymlinks(current); err == nil {
			rest, err := filepath.Rel(current, path)
			if err != nil {
				return path
			}
			return filepath.Join(long, rest)
		}
		if filepath.Dir(current) == current {
			return path
		}
	}
}
