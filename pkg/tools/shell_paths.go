package tools

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// This file finds the paths in a command that lead out of the workspace: relative
// paths through a link or after "cd ..", paths in the home folder and Windows paths
// with a drive letter. It knows words, quotes and simple cd commands, but it is no
// shell: variables, wildcards and what a program does by itself are not followed.

const (
	guardOutside = "Command blocked by safety guard (path outside working dir)"
	guardCd      = "Command blocked by safety guard (cd leaves the workspace; stay inside it and use paths from there)"
	guardBadLink = "Command blocked by safety guard (the path contains a link that cannot be resolved)"
)

// shellWord is a word of a command without its quotes. A shellWord that is a
// separator, such as ";" or "(", has only sep set.
type shellWord struct {
	text string
	sep  byte
}

// splitShellWords splits a command like sh and PowerShell do.
func splitShellWords(command string) []shellWord {
	escape := byte('\\')
	if runtime.GOOS == "windows" {
		escape = '`'
	}
	var words []shellWord
	var text strings.Builder
	inWord := false
	quote := byte(0)
	end := func() {
		if inWord {
			words = append(words, shellWord{text: text.String()})
		}
		text.Reset()
		inWord = false
	}
	for i := 0; i < len(command); i++ {
		c := command[i]
		switch {
		case c == escape && quote != '\'' && i+1 < len(command):
			i++
			text.WriteByte(command[i])
			inWord = true
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				text.WriteByte(c)
			}
		case c == '"' || c == '\'':
			quote = c
			inWord = true
		case c == ' ' || c == '\t' || c == '<' || c == '>':
			end()
		case strings.IndexByte(";|&\n\r(){}", c) >= 0:
			end()
			words = append(words, shellWord{sep: c})
		default:
			text.WriteByte(c)
			inWord = true
		}
	}
	end()
	return words
}

// commandPaths follows the folder that a command works in and checks its paths.
type commandPaths struct {
	tool      *ExecTool
	start     string // working directory, links resolved
	workspace string // links resolved; empty when there is none
}

func (t *ExecTool) newCommandPaths(start string) *commandPaths {
	paths := &commandPaths{tool: t, start: start}
	if t.workingDir != "" {
		if absolute, err := filepath.Abs(t.workingDir); err == nil {
			paths.workspace, _ = resolveLinks(absolute)
		}
	}
	return paths
}

// inside reports whether a path without links may be used. The working directory
// can be a subfolder, but the rest of the workspace is allowed as well.
func (p *commandPaths) inside(path string) bool {
	return isInFolder(path, p.start) || p.insideWorkspace(path)
}

func (p *commandPaths) insideWorkspace(path string) bool {
	return p.workspace != "" && isInFolder(path, p.workspace) || isAllowedPath(path, p.tool.allowedPathPatterns)
}

func isInFolder(path, folder string) bool {
	// Not filepath.IsLocal: it refuses every name with a colon, such as a URL.
	rel, err := filepath.Rel(folder, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// check returns why the command must not run, or "".
func (p *commandPaths) check(command string) string {
	return p.checkFrom(command, p.start, 0)
}

func (p *commandPaths) checkFrom(command, dir string, depth int) string {
	var (
		previous []string // for pushd and popd
		subshell []string // sh returns to the old folder after ")"
		segment  []string
		earlier  strings.Builder
	)
	words := append(splitShellWords(command), shellWord{sep: ';'})
	for _, word := range words {
		if word.sep == 0 {
			segment = append(segment, word.text)
			continue
		}
		if len(segment) > 0 {
			for i, text := range segment {
				if problem := p.checkWord(text, dir, i == 0); problem != "" {
					return problem
				}
			}
			if depth < 3 && startsShell(segment[0]) {
				for _, text := range segment[1:] {
					if problem := p.checkFrom(text, dir, depth+1); problem != "" {
						return problem
					}
				}
				// cmd /c cd out: the words may also be the command itself
				if inner := slices.IndexFunc(segment[1:], isCdCommand); inner >= 0 {
					if _, problem := p.changeDir(segment[1+inner:], dir, earlier.String()); problem != "" {
						return problem
					}
				}
			}
			switch command := strings.ToLower(segment[0]); {
			case command == "popd" || command == "pop-location":
				if len(previous) > 0 {
					dir, previous = previous[len(previous)-1], previous[:len(previous)-1]
				}
			case isCdCommand(command):
				next, problem := p.changeDir(segment, dir, earlier.String())
				if problem != "" {
					return problem
				}
				if command == "pushd" || command == "push-location" {
					previous = append(previous, dir)
				}
				dir = next
			}
			earlier.WriteString(strings.Join(segment, " ") + "\n")
			segment = nil
		}
		if runtime.GOOS != "windows" {
			if word.sep == '(' {
				subshell = append(subshell, dir)
			} else if word.sep == ')' && len(subshell) > 0 {
				dir, subshell = subshell[len(subshell)-1], subshell[:len(subshell)-1]
			}
		}
	}
	return ""
}

func startsShell(command string) bool {
	name := strings.ToLower(filepath.Base(strings.ReplaceAll(command, `\`, "/")))
	switch strings.TrimSuffix(name, ".exe") {
	case "sh", "bash", "dash", "zsh", "cmd", "powershell", "pwsh":
		return true
	}
	return false
}

func isCdCommand(command string) bool {
	switch strings.ToLower(command) {
	case "cd", "chdir", "pushd", "sl", "set-location", "push-location":
		return true
	}
	return false
}

// changeDir returns the folder after a cd command. earlier is the text of the
// commands before it.
func (p *commandPaths) changeDir(segment []string, dir, earlier string) (string, string) {
	target := ""
	for _, argument := range segment[1:] {
		lower := strings.ToLower(argument)
		if value, found := strings.CutPrefix(lower, "-path:"); found {
			target = argument[len(argument)-len(value):]
			break
		}
		if lower == "/d" || len(argument) > 1 && argument[0] == '-' {
			continue
		}
		target = argument
		break
	}
	switch {
	case target == "" && runtime.GOOS != "windows" && strings.EqualFold(segment[0], "cd"):
		target = "~"
	case target == "" || target == "-":
		return dir, ""
	case strings.ContainsAny(target, "$*?["):
		return dir, "" // cannot be known here
	}
	if isHomePath(target) {
		home, err := os.UserHomeDir()
		if err != nil {
			return dir, guardCd
		}
		target = home + target[1:]
	}

	volume := filepath.VolumeName(target)
	next := dir + string(filepath.Separator) + target
	switch {
	case filepath.IsAbs(target):
		next = target
	case volume != "" && !strings.EqualFold(volume, filepath.VolumeName(dir)):
		return dir, guardCd // "D:" or "D:folder"
	case volume != "":
		next = dir + string(filepath.Separator) + target[len(volume):]
	case os.IsPathSeparator(target[0]):
		next = filepath.VolumeName(dir) + target
	}
	resolved, err := resolveLinks(next)
	if err != nil {
		return dir, guardBadLink
	}
	if !p.inside(resolved) {
		return dir, guardCd
	}
	if info, err := os.Stat(resolved); err != nil || !info.IsDir() {
		// A folder that is not there and that no earlier command names, as mkdir or
		// git clone would, cannot be entered. The shell then stays where it is.
		if !strings.Contains(earlier, filepath.Base(resolved)) {
			return dir, ""
		}
	}
	return resolved, ""
}

// isHomePath reports whether a word means the home folder: "~", "~/x" or "~\x".
// The "~" in HEAD~1 or file~ does not.
func isHomePath(word string) bool {
	return word == "~" || len(word) > 1 && word[0] == '~' &&
		(word[1] == '/' || runtime.GOOS == "windows" && word[1] == '\\')
}

// drivePath finds the start of a path such as C:\folder.
var drivePath = regexp.MustCompile(`[A-Za-z]:\\`)

// networkPath finds the start of a path such as \\server\share, \\?\UNC\server or
// \\.\pipe. Programs accept more than one backslash between the parts, but \\n\\t and
// \\bword are text: names of servers have more than one letter there.
var networkPath = regexp.MustCompile(`(?:^|^-\w|[^\w\\/.])(\\{2,}(?:[\w.?-]+[\\/]|[\w.?-]{2,}[\\/]{2,})[^\\/\s"'])`)

var localDevicePath = regexp.MustCompile(`^\\{2,}[?.][\\/]+[A-Za-z]:\\`)

// checkNetworkPaths compares only the text. Looking the path up would already
// contact the server, and Windows would sign in to it.
func (p *commandPaths) checkNetworkPaths(entry string) string {
	for _, at := range networkPath.FindAllStringSubmatchIndex(entry, -1) {
		path := entry[at[2]:]
		if localDevicePath.MatchString(path) {
			continue // \\?\C:\folder is checked like C:\folder
		}
		if end := strings.IndexAny(path, `"'`); end >= 0 {
			path = path[:end]
		}
		path = filepath.Clean(`\\` + strings.TrimLeft(path, `\`))
		if !p.inside(path) {
			return guardOutside
		}
		// The workspace itself is on that server.
		if problem := p.checkPath(path); problem != "" {
			return problem
		}
	}
	return ""
}

// checkOtherDrive finds D: and D:folder, which mean the current folder of another
// drive. Text such as k:v has the same form, so the file has to exist.
func (p *commandPaths) checkOtherDrive(entry, dir string) string {
	if len(entry) < 2 || entry[1] != ':' || filepath.VolumeName(entry) != entry[:2] ||
		len(entry) > 2 && os.IsPathSeparator(entry[2]) || strings.EqualFold(entry[:2], filepath.VolumeName(dir)) {
		return ""
	}
	first, _, _ := strings.Cut(strings.ReplaceAll(entry, "/", `\`), `\`)
	if _, err := os.Lstat(first); err != nil {
		return ""
	}
	return guardOutside
}

// checkWord checks the paths that a word can hold: the word itself, the value of
// --option=value, -Ivalue or -Path:value, and the entries of a,b. Absolute paths
// that start with "/" are checked by guardCommand.
func (p *commandPaths) checkWord(word, dir string, isCommand bool) string {
	if isCommand && !strings.ContainsAny(word, `/\`) {
		return "" // a program from PATH
	}
	// A comma can also be part of a name, so the whole word counts as well.
	for _, entry := range append([]string{word}, strings.Split(word, ",")...) {
		if runtime.GOOS == "windows" {
			if problem := p.checkNetworkPaths(entry); problem != "" {
				return problem
			}
			if problem := p.checkOtherDrive(entry, dir); problem != "" {
				return problem
			}
			drives := drivePath.FindAllStringIndex(entry, -1)
			for _, at := range drives {
				if problem := p.checkDrivePath(entry[at[0]:]); problem != "" {
					return problem
				}
			}
			if len(drives) > 0 {
				entry = entry[:drives[0][0]]
			}
		}
		if problem := p.checkEntry(entry, dir); problem != "" {
			return problem
		}
	}
	return ""
}

func (p *commandPaths) checkDrivePath(path string) string {
	// The word can go on after the path, as in a script for python -c or in a list
	// of folders. Every other path in it is checked by itself.
	if end := strings.IndexAny(path, `"'`); end >= 0 {
		path = path[:end]
	}
	if end := strings.IndexByte(path[2:], ':'); end >= 0 {
		path = path[:2+end] // next path or alternate data stream
	}
	return p.checkPath(path)
}

func (p *commandPaths) checkPath(path string) string {
	resolved, err := resolveLinks(path)
	if err != nil {
		return guardBadLink
	}
	if !p.inside(resolved) {
		return guardOutside
	}
	return ""
}

func (p *commandPaths) checkEntry(entry, dir string) string {
	values := append([]string{entry}, strings.FieldsFunc(entry, func(r rune) bool { return r == '=' || r == ':' })...)
	for _, value := range values {
		if !isHomePath(value) {
			continue
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return guardOutside
		}
		if problem := p.checkPath(home + value[1:]); problem != "" {
			return problem
		}
	}

	if len(entry) > 2 && entry[0] == '-' && entry[1] != '-' {
		values = append(values, entry[2:])
	}
	for _, value := range values {
		value = strings.TrimPrefix(value, "@")
		if value == "" || filepath.VolumeName(value) != "" {
			continue
		}
		path := dir + string(filepath.Separator) + value
		if os.IsPathSeparator(value[0]) {
			if !isRootedPath(value, dir) {
				continue
			}
			path = filepath.VolumeName(dir) + value
		}
		if problem := p.checkPath(path); problem != "" {
			return problem
		}
	}
	return ""
}

// isRootedPath tells \Users\me from text such as the pattern \d+: its first folder
// has to exist. Only Windows has such paths; "/x" is checked by guardCommand.
func isRootedPath(word, dir string) bool {
	if runtime.GOOS != "windows" || word[0] != '\\' || strings.HasPrefix(word, `\\`) {
		return false
	}
	first, _, _ := strings.Cut(strings.TrimLeft(word, `\/`), `\`)
	if first == "" {
		return false
	}
	_, err := os.Lstat(filepath.VolumeName(dir) + `\` + first)
	return err == nil
}
