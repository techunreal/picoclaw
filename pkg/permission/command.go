// Package permission decides which actions of an agent need the user's permission, asks
// for it and keeps what the user allowed.
package permission

import (
	"context"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// ReadOnlyCommand is a command from the short list that runs without a question.
type ReadOnlyCommand struct {
	// Run is the command with the options that keep git from starting programs which the
	// repository names. Without git it is the command itself.
	Run string
	// Env has more of them, for the environment of the command.
	Env []string
}

// ReadOnly reports whether a command only reads. Everything that is not certain counts as
// a change: unknown programs and options, redirections, variables, expressions, script
// blocks and other computers. dir is the folder in which the command would run.
func ReadOnly(command, dir string) (ReadOnlyCommand, bool) {
	return readOnly(command, dir, runtime.GOOS == "windows")
}

var (
	// readCmdlets are the cmdlets with their built-in short names.
	readCmdlets = []string{
		"get-childitem", "gci", "ls", "dir",
		"get-content", "gc", "cat", "type",
		"select-string", "sls",
		"get-location", "gl", "pwd",
		"test-path",
		"select-object", "select",
		"sort-object", "sort",
		"measure-object", "measure",
	}
	// pathsFromPipe take text from the pipe as paths, so that the text of a file could name
	// another computer. Get-Content and Select-String do not.
	pathsFromPipe = []string{"get-childitem", "gci", "ls", "dir", "test-path"}
	readPrograms  = []string{"ls", "cat", "pwd", "head", "tail", "wc", "grep"}
)

// IsNetworkPath reports whether a path can lead to another computer, only by its text:
// Windows signs in to that computer as soon as the path is looked up. A link in the path is
// not followed. The path \\?\C:\folder is one on this computer.
func IsNetworkPath(path string) bool { return isNetworkPath(path, runtime.GOOS == "windows") }

func isNetworkPath(path string, windows bool) bool {
	return windows && (hasDoubleSlash(path) && !longLocalPath.MatchString(path) || objectPath.MatchString(path))
}

var (
	longLocalPath = regexp.MustCompile(`^[\\/]{2}[?.][\\/][A-Za-z]:([\\/]|$)`)
	// objectPath is the form \??\UNC\server, which Windows uses inside.
	objectPath = regexp.MustCompile(`(^|[\\/])\?\?([\\/]|$)`)
)

func hasDoubleSlash(path string) bool {
	return len(path) > 1 && isSlash(rune(path[0])) && isSlash(rune(path[1]))
}

func isSlash(r rune) bool { return r == '/' || r == '\\' }

func readOnly(command, dir string, windows bool) (ReadOnlyCommand, bool) {
	stages, ok := splitCommand(command, windows)
	if !ok || isNetworkPath(dir, windows) {
		return ReadOnlyCommand{}, false
	}
	names := readPrograms
	if windows {
		names = readCmdlets
	}
	result := ReadOnlyCommand{Run: command}
	insertions := map[int]string{}
	usesGit := false
	for _, stage := range stages {
		words := stage.words
		name := words[0].text
		if windows {
			name = strings.ToLower(name)
		}
		switch {
		case words[0].quoted:
			return ReadOnlyCommand{}, false
		case name == "git":
			options, ok := gitReads(words[1:])
			if !ok {
				return ReadOnlyCommand{}, false
			}
			insertions[words[1].end] = options
			usesGit = true
		case isClockOrText(name, stage, windows):
		case slices.Contains(names, name):
			if windows && (slices.ContainsFunc(words[1:], hasDrivePrefix) ||
				stage.afterPipe && slices.Contains(pathsFromPipe, name)) {
				return ReadOnlyCommand{}, false
			}
		default:
			return ReadOnlyCommand{}, false
		}
	}
	if usesGit {
		result.Env = gitEnv()
		if !gitConfigIsHarmless(dir, result.Env) {
			return ReadOnlyCommand{}, false
		}
		for _, at := range slices.Backward(slices.Sorted(maps.Keys(insertions))) {
			result.Run = result.Run[:at] + insertions[at] + result.Run[at:]
		}
	}
	return result, true
}

// isClockOrText reports whether a program only shows the date or plain text. What it shows
// must not go into another program, which could take it for a path.
func isClockOrText(name string, stage stage, windows bool) bool {
	if stage.afterPipe || stage.beforePipe {
		return false
	}
	arguments := stage.words[1:]
	isOption := func(w word) bool { return strings.HasPrefix(w.text, "-") }
	switch {
	case name == "date" && !windows:
		return len(arguments) == 0
	case name == "get-date" && windows:
		return len(arguments) == 0 || len(arguments) == 2 && !arguments[0].quoted &&
			strings.EqualFold(arguments[0].text, "-format") && !isOption(arguments[1]) && !hasDrivePrefix(arguments[1])
	case name == "echo", name == "write-output" && windows:
		return len(arguments) > 0 && !slices.ContainsFunc(arguments, func(w word) bool {
			// sh would replace * and ? with the names of files.
			return isOption(w) || windows && hasDrivePrefix(w) || !windows && strings.ContainsAny(w.text, "*?")
		})
	}
	return false
}

var driveLetter = regexp.MustCompile(`^[A-Za-z]:([\\/][^:]*)?$`)

// hasDrivePrefix finds PowerShell drives that are no disks, such as env: with the
// environment variables, and options with a value after a colon.
func hasDrivePrefix(w word) bool {
	return strings.Contains(w.text, ":") && !driveLetter.MatchString(w.text)
}

type word struct {
	text   string
	quoted bool
	end    int // offset of the first byte after it
}

// stage is one program of a command with its arguments.
type stage struct {
	words      []word
	afterPipe  bool // it gets the output of the stage before it
	beforePipe bool // the next stage gets its output
}

// splitCommand divides a command into its programs with their arguments. It knows only
// words, simple quotes, pipes and separators, and refuses all else.
func splitCommand(command string, windows bool) ([]stage, bool) {
	forbidden := "$(){}[]@%`#&<>!^~"
	if !windows {
		// && joins two commands in sh. In Windows PowerShell it is an error.
		command = strings.ReplaceAll(command, "&&", ";;")
		forbidden += `\`
	}
	if strings.ContainsAny(command, forbidden) && !onlyInGitRevision(command, forbidden) {
		return nil, false
	}
	// Two slashes lead to another computer, which would also get the user's name.
	slash := false
	for _, r := range command {
		if slash && isSlash(r) {
			return nil, false
		}
		slash = isSlash(r)
		// PowerShell also reads typographic quotes and dashes as quotes and dashes.
		if r > unicode.MaxASCII && !unicode.In(r, unicode.L, unicode.M, unicode.N) ||
			r < ' ' && r != '\n' && r != '\r' && r != '\t' || r == 0x7f {
			return nil, false
		}
	}

	var stages []stage
	var words []word
	piped := false // the current stage comes after a pipe
	endStage := func() bool {
		if len(words) == 0 {
			return false
		}
		stages = append(stages, stage{words: words, afterPipe: piped})
		words, piped = nil, false
		return true
	}
	afterPipe := false
	for i := 0; i < len(command); {
		switch c := command[i]; c {
		case ' ', '\t', '\r':
			i++
		case '|':
			if !endStage() {
				return nil, false
			}
			stages[len(stages)-1].beforePipe = true
			afterPipe, piped = true, true
			i++
		case ';', '\n':
			if !endStage() && afterPipe {
				return nil, false
			}
			afterPipe = false
			i++
		default:
			w := word{}
			var text strings.Builder
		letters:
			for i < len(command) {
				switch c := command[i]; c {
				case ' ', '\t', '\r', '\n', '|', ';':
					break letters
				case '"', '\'':
					length := strings.IndexByte(command[i+1:], c)
					if length < 0 {
						return nil, false
					}
					inside := command[i+1 : i+1+length]
					// Windows PowerShell passes a quote inside a word to programs as the
					// end of the word.
					if strings.ContainsAny(inside, "\"'") {
						return nil, false
					}
					text.WriteString(inside)
					w.quoted = true
					i += length + 2
				default:
					text.WriteByte(c)
					i++
				}
			}
			w.text, w.end = text.String(), i
			// Again without the quotes: /""/server is //server.
			if twoSlashes.MatchString(w.text) || windows && objectPath.MatchString(w.text) {
				return nil, false
			}
			words = append(words, w)
			afterPipe = false
		}
	}
	if !endStage() && (afterPipe || len(stages) == 0) {
		return nil, false
	}
	return stages, true
}

var twoSlashes = regexp.MustCompile(`[\\/]{2}`)

// gitRevision matches HEAD~2 and HEAD^, which both shells pass on unchanged.
var gitRevision = regexp.MustCompile(`([A-Za-z0-9])[~^][0-9]*`)

func onlyInGitRevision(command, forbidden string) bool {
	return !strings.ContainsAny(gitRevision.ReplaceAllString(command, "$1"), forbidden)
}

const gitNumber = `[0-9]{1,6}`

var (
	gitStatusOption = regexp.MustCompile(`^(-s|--short|-b|--branch|-sb|--long|--porcelain(=v?[12])?|` +
		`-u(no|normal|all)?|--untracked-files(=(no|normal|all))?)$`)
	gitDiffOption = regexp.MustCompile(`^(-p|-u|--patch|-s|--no-patch|--stat|--shortstat|--numstat|--summary|` +
		`--name-only|--name-status|-w|-b|--no-color|--word-diff|-U` + gitNumber + `|--unified=` + gitNumber + `)$`)
	gitCachedOption = regexp.MustCompile(`^(--cached|--staged)$`)
	gitLogOption    = regexp.MustCompile(`^(-n|-n?` + gitNumber + `|--max-count=` + gitNumber + `|--oneline|--graph|--all|` +
		`--decorate|--abbrev-commit|--reverse|--follow|--merges|--no-merges|--first-parent|` +
		`--(since|until|after|before|author|grep)=[^"']+)$`)
)

// gitReads checks a git command and returns the options that it needs to be safe. The
// options are a list of what is allowed, because git accepts shortened names: --outp
// writes a file.
func gitReads(words []word) (string, bool) {
	if len(words) == 0 {
		return "", false
	}
	var allowed []*regexp.Regexp
	// Submodules have a configuration of their own, so git must not look into them.
	add := " --no-ext-diff --no-textconv"
	switch words[0].text {
	case "status":
		allowed, add = []*regexp.Regexp{gitStatusOption}, " --ignore-submodules=dirty"
	case "diff":
		allowed, add = []*regexp.Regexp{gitDiffOption, gitCachedOption}, add+" --ignore-submodules=dirty"
	case "show", "log":
		allowed, add = []*regexp.Regexp{gitDiffOption, gitLogOption}, add+" --submodule=short"
	default:
		return "", false
	}
	for i, w := range words {
		// Windows programs split their command line themselves. Only a word without
		// spaces and quotes certainly stays one word.
		if w.quoted || strings.ContainsAny(w.text, "*?") {
			return "", false
		}
		if i == 0 || w.text == "--" || !strings.HasPrefix(w.text, "-") {
			continue
		}
		if !slices.ContainsFunc(allowed, func(option *regexp.Regexp) bool { return option.MatchString(w.text) }) {
			return "", false
		}
	}
	return add, true
}

var gitOff = [][2]string{
	{"core.fsmonitor", "false"},
	{"core.hookspath", "/dev/null"},
	{"safe.barerepository", "explicit"},
	{"status.submodulesummary", "false"},
	{"log.showsignature", "false"},
}

// gitEnv switches off what git would otherwise start by itself: the file system monitor,
// hooks, downloads for a partial clone, and a bare repository that is part of the files.
func gitEnv() []string {
	count, _ := strconv.Atoi(os.Getenv("GIT_CONFIG_COUNT"))
	env := []string{"GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_PAGER=cat", "GIT_TERMINAL_PROMPT=0"}
	for _, entry := range gitOff {
		n := strconv.Itoa(count)
		env = append(env, "GIT_CONFIG_KEY_"+n+"="+entry[0], "GIT_CONFIG_VALUE_"+n+"="+entry[1])
		count++
	}
	return append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(count))
}

// harmlessGitConfig is what an ordinary repository has in its own configuration. Other
// entries can name programs, and some of them, such as filters, have free names. The
// first two are switched off by gitEnv.
var harmlessGitConfig = regexp.MustCompile(`(?i)^(` +
	`core\.(fsmonitor|hookspath)|` +
	`core\.(repositoryformatversion|filemode|logallrefupdates|symlinks|ignorecase|precomposeunicode|autocrlf|eol|safecrlf|longpaths)|` +
	`extensions\.(objectformat|refstorage)|` +
	`user\.(name|email)|` +
	`remote\..*\.(url|pushurl|fetch|gh-resolved)|` +
	`branch\..*|` +
	`pull\.(rebase|ff)|push\.(default|autosetupremote)|` +
	`submodule\..*\.(url|active)|submodule\.active|` +
	`lfs\.repositoryformatversion)$`)

// gitConfigIsHarmless reads the configuration of the repository in dir, which starts
// nothing. It also makes sure that this version of git knows the settings of gitEnv.
func gitConfigIsHarmless(dir string, env []string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "config", "--null", "--show-scope", "--list")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	hideWindow(cmd)
	output, err := cmd.Output()
	if err != nil {
		return false
	}
	fields := strings.Split(strings.TrimSuffix(string(output), "\x00"), "\x00")
	switchedOff := 0
	found := false // git leaves out a bare repository among the files, and there may be none at all
	for i := 0; i+1 < len(fields); i += 2 {
		key, value, _ := strings.Cut(fields[i+1], "\n")
		switch fields[i] {
		case "system", "global":
			// The user chose these.
		case "command":
			if slices.Contains(gitOff, [2]string{strings.ToLower(key), value}) {
				switchedOff++
			}
		default:
			found = true
			if strings.EqualFold(key, "core.bare") && value == "false" {
				continue
			}
			if !harmlessGitConfig.MatchString(key) {
				return false
			}
		}
	}
	return found && switchedOff >= len(gitOff)
}

// ReadsNetwork reports whether a command gets something from the internet, as far as its
// text shows. Installing packages does not count: what the model sees of it is a list of
// names, and most programming work starts with it.
func ReadsNetwork(command string) bool { return networkCommand.MatchString(command) }

var networkCommand = regexp.MustCompile(`(?i)(^|[^\w.-])(` +
	`curl|wget|iwr|irm|invoke-webrequest|invoke-restmethod|start-bitstransfer|bitsadmin|certutil|ftp|sftp|scp|` +
	`git\s+(-\S+\s+(\S+\s+)?)*(clone|fetch|pull)|` +
	`gh\s+(api|repo|pr|issue|release|gist|run|search)` +
	`)(\.exe)?($|[\s;|&)"\x27])|` +
	`net\.webclient|httpclient|downloadstring|downloadfile|webrequest\]|urllib|requests\.get`)
