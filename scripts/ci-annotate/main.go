// Command ci-annotate reads test logs and prints one GitHub annotation for every
// failed test, so the reason is visible on the run page without signing in.
//
//	go run ./scripts/ci-annotate test.log [more.log ...]
//
// It understands the output of "go build", "go vet", "go test" and "node --test".
// Annotations are public: only short error lines are copied and anything that
// looks like a credential is hidden.
package main

import (
	"fmt"
	"os"
	"regexp"
	"strings"
)

const (
	modulePrefix   = "github.com/sipeed/picoclaw/"
	frontendPrefix = "web/frontend/"

	// GitHub shows ten errors per step and drops the rest.
	maxAnnotations = 10
	maxLines       = 8
	maxLineLength  = 240
)

type failure struct {
	title string
	pkg   string
	file  string // relative to the repository
	line  string
	lines []string

	indent int
}

func main() {
	var failures []*failure
	for _, path := range os.Args[1:] {
		data, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ci-annotate: %v\n", err)
			continue
		}
		failures = append(failures, parse(string(data))...)
	}
	for _, line := range render(failures, newRedactor(os.Environ())) {
		fmt.Println(line)
	}
}

var (
	ansi        = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
	goFail      = regexp.MustCompile(`^( *)--- FAIL: (\S+)`)
	goOtherTest = regexp.MustCompile(`^ *--- (PASS|SKIP|BENCH): `)
	goPackage   = regexp.MustCompile(`^(FAIL|ok  )\t(\S+)(.*)$`)
	goBuild     = regexp.MustCompile(`^# (\S+)`)
	goLocation  = regexp.MustCompile(`^\s*(?:vet: )?([\w./\\-]+\.go):(\d+)(?::\d+)?: ?(.*)$`)
	goFrame     = regexp.MustCompile(`^\s+(\S.*\.go):(\d+)(?: \+0x[0-9a-f]+)?$`)
	goCrash     = regexp.MustCompile(`^(panic: |fatal error: )`)
	nodeWhere   = regexp.MustCompile(`^test at (.+?):(\d+):\d+$`)
	nodeFail    = regexp.MustCompile(`^\s*✖ (.+?) \([\d.]+ms\)$`)
)

func parse(log string) []*failure {
	log = strings.ReplaceAll(ansi.ReplaceAllString(log, ""), "\r\n", "\n")
	if _, summary, ok := strings.Cut(log, "✖ failing tests:"); ok {
		return parseNode(strings.Split(summary, "\n"))
	}
	return parseGo(strings.Split(log, "\n"))
}

func parseGo(lines []string) []*failure {
	var (
		result []*failure
		builds = map[string]*failure{}

		// State of the package whose output is being read.
		tests   []*failure
		current *failure
		build   *failure
		races   []string
		crash   []string
		tail    []string
	)
	for i := 0; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], " \t")

		if m := goPackage.FindStringSubmatch(line); m != nil {
			pkg := m[2]
			if m[1] == "FAIL" && builds[pkg] == nil {
				if len(crash) > 0 {
					// The test that panicked is the last one reported and has no text.
					if n := len(tests); n > 0 && len(tests[n-1].lines) == 0 {
						tests[n-1].lines = crash
					} else {
						tests = append(tests, &failure{title: shortPackage(pkg), lines: crash})
					}
				}
				tests = dropParents(tests)
				if len(tests) == 0 {
					text := append(races, tail...)
					if len(text) == 0 {
						text = []string{strings.TrimSpace(m[3])}
					}
					tests = []*failure{{title: shortPackage(pkg), lines: text}}
				}
				for _, test := range tests {
					test.pkg = pkg
					test.locate()
				}
				result = append(result, tests...)
			}
			tests, current, build, races, crash, tail = nil, nil, nil, nil, nil, nil
			continue
		}
		if m := goBuild.FindStringSubmatch(line); m != nil {
			if builds[m[1]] == nil {
				builds[m[1]] = &failure{title: shortPackage(m[1]) + " does not build", pkg: m[1]}
				result = append(result, builds[m[1]])
			}
			build, current = builds[m[1]], nil
			continue
		}
		if build != nil {
			if goLocation.MatchString(line) || strings.HasPrefix(line, "\t") {
				build.lines = append(build.lines, line)
				build.locateBuild()
				continue
			}
			build = nil
		}
		if line == "WARNING: DATA RACE" {
			var race string
			race, i = readRace(lines, i+1)
			races = append(races, race)
			continue
		}
		if goCrash.MatchString(line) && len(crash) == 0 {
			crash = readCrash(lines, i)
			current = nil
			continue
		}
		if m := goFail.FindStringSubmatch(line); m != nil {
			current = &failure{title: m[2], indent: len(m[1]), lines: races}
			races = nil
			tests = append(tests, current)
			continue
		}
		if goOtherTest.MatchString(line) {
			current = nil
			continue
		}
		if strings.TrimSpace(line) == "" || line == "FAIL" {
			continue
		}
		if current != nil && len(line)-len(strings.TrimLeft(line, " ")) > current.indent {
			current.lines = append(current.lines, line)
			continue
		}
		if len(crash) == 0 {
			tail = append(tail, line)
			if len(tail) > 3 {
				tail = tail[1:]
			}
		}
	}
	// Output that was cut off before the package line.
	result = append(result, dropParents(tests)...)

	// "go vet" also prints "# package" for packages it only had to skip.
	kept := result[:0]
	for _, f := range result {
		if builds[f.pkg] != f || len(f.lines) > 0 {
			kept = append(kept, f)
		}
	}
	return kept
}

// readRace returns the two places that touched the same memory.
func readRace(lines []string, start int) (string, int) {
	var places []string
	wanted := false
	i := start
	for ; i < len(lines) && !strings.HasPrefix(lines[i], "======"); i++ {
		line := lines[i]
		switch {
		case strings.Contains(line, " at 0x") && strings.Contains(line, " by "):
			wanted = true
		case strings.HasPrefix(line, "Goroutine "):
			wanted = false
		case wanted:
			if file, number, ok := repoFrame(line); ok {
				places = append(places, file+":"+number)
				wanted = false
			}
		}
	}
	if len(places) == 0 {
		return "data race", i
	}
	return "data race: " + strings.Join(places, " and "), i
}

// readCrash returns the panic text, the tests that were running at a timeout and
// the first place in this repository.
func readCrash(lines []string, start int) []string {
	var text []string
	i := start
	for ; i < len(lines) && !strings.HasPrefix(lines[i], "goroutine "); i++ {
		if goPackage.MatchString(lines[i]) {
			return text
		}
		if strings.TrimSpace(lines[i]) != "" && len(text) < maxLines-1 {
			text = append(text, strings.TrimSpace(lines[i]))
		}
	}
	for ; i < len(lines) && !goPackage.MatchString(lines[i]); i++ {
		if file, number, ok := repoFrame(lines[i]); ok {
			return append(text, "at "+file+":"+number)
		}
	}
	return text
}

var repoFolders = regexp.MustCompile(`(?:^|/)((?:pkg|cmd|web|internal|integration|scripts)/.*\.go)$`)

func repoFrame(line string) (file, number string, ok bool) {
	m := goFrame.FindStringSubmatch(line)
	if m == nil {
		return "", "", false
	}
	path := strings.ReplaceAll(m[1], `\`, "/")
	if strings.Contains(path, "/pkg/mod/") || strings.Contains(path, "/src/runtime/") ||
		strings.Contains(path, "/src/testing/") {
		return "", "", false
	}
	found := repoFolders.FindStringSubmatch(path)
	if found == nil {
		return "", "", false
	}
	return found[1], m[2], true
}

// dropParents removes tests that failed only because a subtest failed.
func dropParents(tests []*failure) []*failure {
	var kept []*failure
	for i, test := range tests {
		if len(test.lines) == 0 && i+1 < len(tests) && strings.HasPrefix(tests[i+1].title, test.title+"/") {
			continue
		}
		kept = append(kept, test)
	}
	return kept
}

func shortPackage(pkg string) string { return strings.TrimPrefix(pkg, modulePrefix) }

// locate takes the file and line from the last "file_test.go:12: text", because
// notes from t.Log come before the error. testing.go is Go's own file.
func (f *failure) locate() {
	for i := len(f.lines) - 1; i >= 0; i-- {
		if m := goLocation.FindStringSubmatch(f.lines[i]); m != nil &&
			!strings.ContainsAny(m[1], `/\`) && m[1] != "testing.go" {
			f.file, f.line = shortPackage(f.pkg)+"/"+m[1], m[2]
			return
		}
	}
}

func (f *failure) locateBuild() {
	if m := goLocation.FindStringSubmatch(f.lines[0]); m != nil {
		f.file, f.line = strings.TrimPrefix(strings.ReplaceAll(m[1], `\`, "/"), "./"), m[2]
	}
}

func parseNode(lines []string) []*failure {
	var (
		result      []*failure
		current     *failure
		file, where string
	)
	for _, line := range lines {
		if m := nodeWhere.FindStringSubmatch(line); m != nil {
			file, where = frontendPrefix+strings.ReplaceAll(m[1], `\`, "/"), m[2]
			current = nil
			continue
		}
		if m := nodeFail.FindStringSubmatch(line); m != nil {
			current = &failure{title: m[1], file: file, line: where}
			result = append(result, current)
			continue
		}
		text := strings.TrimSpace(line)
		if current == nil || text == "" {
			continue
		}
		if strings.HasPrefix(text, "at ") { // the stack and the raw error follow
			current = nil
			continue
		}
		current.lines = append(current.lines, text)
	}
	return result
}

func render(failures []*failure, redact func(string) string) []string {
	if len(failures) == 0 {
		return []string{"::error title=No failed test found::The step failed, but its log names no test."}
	}
	shown := failures
	if len(failures) > maxAnnotations {
		shown = failures[:maxAnnotations-1]
	}
	var out []string
	for _, f := range shown {
		properties := "title=" + escapeProperty(redact(f.title))
		if f.file != "" {
			properties = "file=" + escapeProperty(f.file) + ",line=" + f.line + "," + properties
		}
		out = append(out, "::error "+properties+"::"+escapeData(redact(message(f))))
	}
	if rest := failures[len(shown):]; len(rest) > 0 {
		var names []string
		for _, f := range rest {
			names = append(names, f.title)
		}
		text := cut(redact(strings.Join(names, "\n")), 3000)
		out = append(out, fmt.Sprintf("::error title=%d more failed::%s", len(rest), escapeData(text)))
	}
	return out
}

func message(f *failure) string {
	var lines []string
	if f.pkg != "" {
		lines = append(lines, shortPackage(f.pkg))
	}
	kept := 0
	for _, line := range f.lines {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" || strings.HasPrefix(line, "Error Trace:") {
			continue
		}
		if kept == maxLines {
			lines = append(lines, "...")
			break
		}
		lines = append(lines, line)
		kept++
	}
	if kept == 0 {
		lines = append(lines, "failed without a message")
	}
	return strings.Join(lines, "\n")
}

// cut shortens text without splitting a character.
func cut(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "..."
}

func escapeData(s string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(s)
}

func escapeProperty(s string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A", ":", "%3A", ",", "%2C").Replace(s)
}
