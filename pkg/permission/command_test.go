package permission

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestReadOnly(t *testing.T) {
	both := []string{
		"ls", "ls src", "cat a.txt", "pwd", "cat a.txt | cat", "ls; pwd", "ls\npwd", "ls\r\npwd\r\n", "ls ;",
		"cat 'a b.txt'", `cat "a b.txt"`, "cat şifa.txt", "ls *.go",
	}
	for system, commands := range map[string]map[string]bool{
		"windows": {
			`Get-ChildItem -Recurse -Filter *.go`: true, `GET-CONTENT .\a.txt -TotalCount 5`: true,
			`gc C:\work\a.txt | Select-String foo | Select-Object -First 3`: true,
			`dir C:\`: true, `Test-Path a.txt`: true, `Get-Content a.txt, b.txt`: true,
			`type a.txt|sort|measure`: true,

			`grep x a.txt`: false, `ls && pwd`: false, `Get-ChildItem env:`: false, `gc env:PATH`: false,
			`ls | % { rm $_ }`: false, `ls | % Delete`: false, `ls | ForEach-Object Delete`: false,
			`ls | Out-File x`: false, `ls | Set-Content x`: false, `ls | tee x`: false,
			`gc \\server\share\a`: false, `gc //server/share/a`: false, `gc \/server\share`: false,
			`gc -Path:C:\a`: false, `gc FileSystem::a`: false, `gc HKLM:\Software`: false,
			"g`c a.txt": false, `gc “a.txt”`: false, `ls –Recurse`: false, "ls\u00a0-Recurse": false,
			`.\ls`: false, `ls.exe`: false, `C:\tools\ls a`: false, `. ls`: false, `& ls`: false,
			`Get-Content a.txt -Wait; Remove-Item a.txt`: false,
		},
		"linux": {
			"grep -rn foo .": true, "head -5 a.txt": true, "tail a.txt | wc -l": true, "ls && pwd": true,

			"get-childitem": false, "LS": false, "ls & rm a": false, "ls || rm a": false, `cat a\ b`: false,
			"FOO=1 ls": false, "cat <a": false, "sort -o a b": false, "find . -delete": false, "cat ~/.ssh/id": false,
			"cat a | tee b": false, "ls && rm a": false, "cat a # b": false,
		},
	} {
		for _, command := range both {
			commands[command] = true
		}
		for _, command := range []string{
			"", " ", ";", "|", "ls |", "| ls", "ls | | ls", "ls | ; ls", "ls > a", "ls >> a", "ls $(rm a)", "ls `rm a`",
			"ls $x", "cat 'a", `cat "a`, `'ls'`, `"ls" a`, "ls (rm a)", "ls {a}", "ls @x", "rm a", "ls; rm a", "ls\nrm a",
			"ls | rm", "ls \x00a", `cat "a'b"`, `cat 'a"b'`, "python a.py", "npm test", "ls ../a > /dev/null",
		} {
			commands[command] = false
		}
		for command, want := range commands {
			got, ok := readOnly(command, t.TempDir(), system == "windows")
			if ok != want {
				t.Errorf("%s: %q = %v", system, command, ok)
			}
			if ok && (got.Run != command || got.Env != nil) {
				t.Errorf("%s: %q was changed: %+v", system, command, got)
			}
		}
	}
}

// Opening a path on another computer signs in there with the user's account. The tests only
// look at the text; none of them opens such a path.
func TestReadOnlyStaysOnThisComputer(t *testing.T) {
	dir := t.TempDir()
	for command, want := range map[string]bool{
		// Quotes in the middle of a word are not part of it.
		`Get-Content /""/server/share/x`: false, `Get-Content \''\server\share\x`: false,
		`Get-Content "/"'/server/share'`: false, `Get-Content a,"/"/server/share`: false,
		`Get-Content "\"\server\share`: false, `gc C:\a.txt,\''\server\share`: false,
		`Select-String foo /""/server/share/x`: false, `Select-String -Pattern foo -Path \''\server\share\x`: false,
		`Test-Path /""/server/share`: false, `Test-Path \''\server\share`: false, `ls /""/server/share`: false,
		`Get-ChildItem C:\ -Filter \''\server\share\*`: false,
		// Windows' own form of all paths.
		`Get-Content -LiteralPath \??\UNC\server\share\x`: false, `gc /??/UNC/server/share/x`: false,
		`gc C:\??\UNC\server\share\x`: false, `gc \?""?\UNC\server\share\x`: false,
		// These take text from the pipe as paths.
		`Get-Content paths.txt | Get-ChildItem`: false, `Get-Content paths.txt | Test-Path`: false,
		`gc paths.txt | sort | dir`: false, `Get-ChildItem | gci`: false,
		`Get-ChildItem | Select-Object -ExpandProperty Target | Get-ChildItem`: false,
		// These do not.
		`Get-ChildItem | Get-Content`: true, `Get-ChildItem -Recurse | Select-String foo`: true,
		`Get-Content a.txt | Select-String foo`: true, `Get-Content a.txt; Get-ChildItem`: true,
		`Get-Content "C:\work\a b.txt","c d.txt"`: true, `Get-Content 'a'/'b.txt'`: true, `dir a?.txt`: true,
		`Select-String "a\d" b.txt`: true,
	} {
		if _, ok := readOnly(command, dir, true); ok != want {
			t.Errorf("%q = %v", command, ok)
		}
	}
	for folder, want := range map[string]bool{
		`C:\work`: true, `\\?\C:\work`: true, `\\server\share`: false, `//server/share`: false, `\/server\share`: false,
		`\\?\UNC\server\share`: false, `\\.\UNC\server\share`: false, `\??\UNC\server\share`: false,
		`\\?\GLOBALROOT\Device\Mup\server\share`: false,
	} {
		if _, ok := readOnly("Get-ChildItem", folder, true); ok != want {
			t.Errorf("in %q = %v", folder, ok)
		}
	}
	if _, ok := readOnly("ls", "//work", false); !ok {
		t.Error("two slashes mean another computer only on Windows")
	}
}

// Get-Date and plain text change nothing. What they write must not become the input of
// another command.
func TestReadOnlyClockAndText(t *testing.T) {
	dir := t.TempDir()
	for command, want := range map[string]bool{
		"Get-Date": true, "get-date": true, "Get-Date -Format yyyy-MM-dd": true, `Get-Date -Format "dd.MM.yyyy HHmm"`: true,
		"get-date -format o": true, "Get-Date; Get-ChildItem": true, "Get-Date\nGet-Location": true,
		"Get-Date -Format": false, "Get-Date -Format a b": false, "Get-Date -Date 1.1.2026": false, "Get-Date 1.1.2026": false,
		"Get-Date -DisplayHint Date": false, "Get-Date -Format HH:mm": false, "Get-Date -f o": false,
		"Get-Date | Get-Content": false, "Get-Date | Select-Object Year": false, "Get-Date > a.txt": false, "Set-Date 1.1.2026": false,
		"(Get-Date).Year": false, "Get-Date -Format $x": false, "Get-Date; rm a": false, "Get-ChildItem | Get-Date": false,

		"Write-Output bir": true, "echo bir": true, "ECHO bir iki": true, `echo "bir, iki. Tamam"`: true, "echo 'ş ı 日本'": true,
		"write-output bir; Get-Content a.txt": true, "echo a-b": true,
		"echo": false, "Write-Output": false, "echo -n a": false, "Write-Output -InputObject a": false, "write a": false,
		"echo a | Get-Content": false, "echo a | sort": false, "Get-Content a.txt | echo b": false,
		"echo a > b.txt": false, "echo $env:PATH": false, `echo "$x"`: false, "echo $(rm a)": false, "echo (rm a)": false,
		"echo a & rm b": false, "echo a; rm b": false, "echo a\nrm b": false, "echo env:PATH": false, `echo \\server\share`: false,
		"echo `a": false, "echo @a": false, "Write-Host a": false, "'echo' a": false, "echo.exe a": false,
	} {
		if _, ok := readOnly(command, dir, true); ok != want {
			t.Errorf("windows: %q = %v", command, ok)
		}
	}
	for command, want := range map[string]bool{
		"date": true, "echo bir": true, `echo "bir iki"`: true, "date && ls": true,
		"date -s 1": false, "date 010100002026": false, "date | cat": false, "echo a | cat": false, "echo -e a": false,
		"echo a > b": false, "echo $HOME": false, "echo *": false, "echo a && rm b": false, "Get-Date": false, "Write-Output a": false,
	} {
		if _, ok := readOnly(command, dir, false); ok != want {
			t.Errorf("linux: %q = %v", command, ok)
		}
	}
}

// PowerShell does not take the text of a file for a path, unlike that of Get-ChildItem.
// This is why Get-Content and Select-String may follow a pipe.
func TestPipedTextIsNoPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("needs Windows PowerShell")
	}
	dir := t.TempDir()
	write(t, filepath.Join(dir, "target.txt"), "SECRET")
	write(t, filepath.Join(dir, "paths.txt"), filepath.Join(dir, "target.txt")+"\r\n")
	for command, reads := range map[string]bool{
		"Get-Content paths.txt | Get-Content":                                        false,
		"Get-Content paths.txt | Sort-Object | Get-Content":                          false,
		"Get-Content paths.txt | Select-Object -First 1 | Get-Content":               false,
		"Get-Content paths.txt | Select-String SECRET":                               false,
		"Get-Content paths.txt | Select-String target | Get-Content":                 false,
		"Get-Content paths.txt | Select-Object -ExpandProperty Length | Get-Content": false,
		"Get-ChildItem target.txt | Get-Content":                                     true, // the test can notice it
	} {
		cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", command)
		cmd.Dir = dir
		output, _ := cmd.CombinedOutput()
		if strings.Contains(string(output), "SECRET\r\n") != reads {
			t.Errorf("%s: %s", command, output)
		}
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
}

// newRepository has two commits and a changed file, whose attributes name a filter and a
// diff driver.
func newRepository(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "none"))
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	git(t, dir, "config", "user.name", "a")
	git(t, dir, "config", "user.email", "a@example.com")
	write(t, filepath.Join(dir, ".gitattributes"), "*.txt diff=own filter=own\n")
	write(t, filepath.Join(dir, "f.txt"), "one\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "one")
	write(t, filepath.Join(dir, "f.txt"), "two\n")
	git(t, dir, "commit", "-qam", "two")
	write(t, filepath.Join(dir, "f.txt"), "three\n")
	return dir
}

func TestReadOnlyGit(t *testing.T) {
	dir := newRepository(t)
	git(t, dir, "remote", "add", "origin", "https://example.com/a.git")
	for command, want := range map[string]bool{
		"git status": true, "git status --short": true, "git status -sb": true, "git log --oneline -5": true, "git log -n 3": true,
		"git diff": true, "git diff --cached --stat": true, "git diff HEAD~1 -- f.txt": true, "git show HEAD": true,
		"git show HEAD^": true, "git show HEAD:f.txt": true, "git log -p f.txt": true, "git status; git diff": true,

		"git": false, "git push": false, "git add .": false, "git commit -m a": false, "git checkout f.txt": false, "git branch x": false,
		"git diff --output=a": false, "git diff --outp=a": false, "git log --output a": false, "git diff --ext-diff": false,
		"git show --textconv": false, "git log --show-signature": false, "git diff --no-index a b": false,
		"git -C .. status": false, "git -c a.b=c status": false, "git --git-dir=x status": false, "git Status": false,
		"git log '--output=a'": false, `git diff "a b"`: false, "git diff *": false, "git stat": false, "'git' status": false,
		"git show @{u}": false, "git diff --submodule=log": false, "git status --no-optional-locks": false,
	} {
		if _, ok := ReadOnly(command, dir); ok != want {
			t.Errorf("%q = %v", command, ok)
		}
	}
	if _, ok := ReadOnly("git status", t.TempDir()); ok {
		t.Error("a folder without a repository was accepted")
	}
}

// runReadOnly runs the command as the exec tool does.
func runReadOnly(t *testing.T, command ReadOnlyCommand, dir string) string {
	t.Helper()
	cmd := exec.Command("sh", "-c", command.Run)
	if runtime.GOOS == "windows" {
		cmd = exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", command.Run)
	}
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), command.Env...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Errorf("%s: %v: %s", command.Run, err, output)
	}
	return string(output)
}

// A repository can name programs that git starts by itself. Such a command either asks,
// or it runs without them.
func TestReadOnlyGitStartsNothingOfTheRepository(t *testing.T) {
	const program = "touch ../ran.txt"
	setting := func(key, value string) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) { git(t, dir, "config", key, value) }
	}
	commands := []string{"git status", "git diff", "git show", "git log -p"}
	for name, test := range map[string]struct {
		prepare func(t *testing.T, dir string)
		asks    bool
		// proof is a command that starts the program when git is not told otherwise.
		proof string
	}{
		"file system monitor": {setting("core.fsmonitor", program+" #"), false, "git status"},
		"external diff":       {setting("diff.external", program+" #"), true, "git diff"},
		"driver":              {setting("diff.own.command", program+" #"), true, "git diff"},
		"textconv":            {setting("diff.own.textconv", program+"; cat"), true, "git show"},
		"clean filter":        {setting("filter.own.clean", program+"; cat"), true, "git diff"},
		"filter process":      {setting("filter.own.process", program+" #"), true, "git diff"},
		"hook": {func(t *testing.T, dir string) {
			write(t, filepath.Join(dir, ".git", "hooks", "post-index-change"), "#!/bin/sh\n"+program+"\n")
		}, false, "git status"},
		"hooks path": {func(t *testing.T, dir string) {
			write(t, filepath.Join(dir, "own", "post-index-change"), "#!/bin/sh\n"+program+"\n")
			git(t, dir, "config", "core.hooksPath", "own")
		}, false, "git status"},
		"included file": {func(t *testing.T, dir string) {
			write(t, filepath.Join(dir, "more"), "[diff]\n\texternal = "+program+"\n")
			git(t, dir, "config", "include.path", "../more")
		}, true, "git diff"},
		"other work tree": {setting("core.worktree", ".."), true, ""},
		"partial clone":   {setting("extensions.partialClone", "origin"), true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			dir := filepath.Join(parent, "repo")
			if err := os.Rename(newRepository(t), dir); err != nil {
				t.Fatal(err)
			}
			test.prepare(t, dir)
			ran := filepath.Join(parent, "ran.txt")
			// git status writes the index, and then runs the hook, only when a file has a new
			// time but the same content.
			minutes := 0
			touch := func() {
				minutes++
				at := time.Now().Add(-time.Duration(minutes) * time.Minute)
				if err := os.Chtimes(filepath.Join(dir, ".gitattributes"), at, at); err != nil {
					t.Fatal(err)
				}
			}
			for _, command := range commands {
				touch()
				safe, ok := ReadOnly(command, dir)
				if ok == test.asks {
					t.Errorf("%s: runs without a question = %v", command, ok)
				}
				if ok {
					runReadOnly(t, safe, dir)
				}
				if _, err := os.Stat(ran); err == nil {
					t.Fatalf("%s started the program", command)
				}
			}
			if test.proof == "" {
				return
			}
			touch()
			cmd := exec.Command("git", strings.Fields(test.proof)[1:]...)
			cmd.Dir = dir
			output, _ := cmd.CombinedOutput()
			if _, err := os.Stat(ran); err != nil {
				t.Errorf("the test proves nothing: %s does not start the program: %s", test.proof, output)
			}
		})
	}
}

// Files of a cloned repository can contain a bare repository with a configuration.
func TestReadOnlyGitInBareRepository(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "repo", "docs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	newRepository(t) // for the environment
	git(t, dir, "init", "-q", "--bare")
	git(t, dir, "config", "core.bare", "false")
	git(t, dir, "config", "core.worktree", ".")
	git(t, dir, "config", "core.fsmonitor", "touch ../ran.txt #")
	for _, command := range []string{"git status", "git diff", "git log", "git show"} {
		if _, ok := ReadOnly(command, dir); ok {
			t.Errorf("%s runs without a question", command)
		}
	}
	if _, err := os.Stat(filepath.Join(parent, "repo", "ran.txt")); err == nil {
		t.Error("the check itself started the program")
	}
	cmd := exec.Command("git", "status")
	cmd.Dir = dir
	output, _ := cmd.CombinedOutput()
	if _, err := os.Stat(filepath.Join(parent, "repo", "ran.txt")); err != nil {
		t.Errorf("the test proves nothing: %s", output)
	}
}

func TestReadOnlyGitStaysOutOfSubmodules(t *testing.T) {
	dir := newRepository(t)
	inner := filepath.Join(dir, "inner")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, inner, "init", "-q")
	git(t, inner, "config", "user.name", "a")
	git(t, inner, "config", "user.email", "a@example.com")
	write(t, filepath.Join(inner, ".gitattributes"), "* filter=own\n")
	write(t, filepath.Join(inner, "g.txt"), "one")
	git(t, inner, "add", ".")
	git(t, inner, "commit", "-qm", "one")
	write(t, filepath.Join(dir, ".gitmodules"), "[submodule \"inner\"]\n\tpath = inner\n\turl = ./inner\n\tignore = none\n")
	git(t, dir, "add", ".gitmodules", "inner")
	git(t, dir, "commit", "-qm", "inner")
	git(t, inner, "config", "filter.own.clean", "touch ../../ran.txt; cat")
	write(t, filepath.Join(inner, "g.txt"), "two") // the same size, so git has to read it

	ran := filepath.Join(filepath.Dir(dir), "ran.txt")
	for _, command := range []string{"git status", "git diff", "git log -p", "git show"} {
		safe, ok := ReadOnly(command, dir)
		if !ok {
			t.Errorf("%s asks", command)
			continue
		}
		runReadOnly(t, safe, dir)
		if _, err := os.Stat(ran); err == nil {
			t.Fatalf("%s started the program of the submodule", command)
		}
	}
	cmd := exec.Command("git", "status")
	cmd.Dir = dir
	output, _ := cmd.CombinedOutput()
	if _, err := os.Stat(ran); err != nil {
		t.Errorf("the test proves nothing: %s", output)
	}
}

func TestReadOnlyGitShowsTheSame(t *testing.T) {
	dir := newRepository(t)
	safe, ok := ReadOnly("git diff --stat; git log --oneline -1", dir)
	if !ok {
		t.Fatal("it asks")
	}
	if output := runReadOnly(t, safe, dir); !strings.Contains(output, "1 file changed") || !strings.Contains(output, "two") {
		t.Errorf("output = %q", output)
	}
}

func TestReadsNetwork(t *testing.T) {
	for command, want := range map[string]bool{
		"curl https://example.com": true, "Invoke-WebRequest x -OutFile y": true, "iwr x": true, "cd a; git clone x": true,
		"git -C a pull": true, "curl.exe x": true, "(New-Object Net.WebClient).DownloadString('x')": true, "gh pr view 1": true,
		"npm install": false, "pip install x": false, "go test ./...": false, "git status": false, "git commit -m fetch": false,
		"cat curl.txt": false, "ls": false, "python build.py": false,
	} {
		if got := ReadsNetwork(command); got != want {
			t.Errorf("%q = %v", command, got)
		}
	}
}
