package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// linkFolder links two folders without special rights: with a junction on Windows
// and a symbolic link elsewhere. So these tests are never skipped.
func linkFolder(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		linkDir(t, target, link)
		return
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
}

// linkedWorkspace adds folders and links to guardWorkspace:
//
//	out  -> <parent>/outside     leads out
//	in   -> <workspace>/skills   stays inside
//	gone -> <parent>/missing     leads out to a folder that does not exist
func linkedWorkspace(t *testing.T) (parent, workspace string, tool *ExecTool) {
	t.Helper()
	parent, workspace = guardWorkspace(t)
	for _, dir := range []string{filepath.Join(workspace, "repo", "src"), filepath.Join(parent, "missing")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for path, content := range map[string]string{
		filepath.Join(workspace, "repo", "my file.txt"):    "inside\n",
		filepath.Join(workspace, "repo", "v1.2.final.txt"): "inside\n",
		filepath.Join(workspace, "script.py"):              "print('inside')\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	linkFolder(t, filepath.Join(parent, "outside"), filepath.Join(workspace, "out"))
	linkFolder(t, filepath.Join(workspace, "skills"), filepath.Join(workspace, "in"))
	linkFolder(t, filepath.Join(parent, "missing"), filepath.Join(workspace, "gone"))
	if err := os.Remove(filepath.Join(parent, "missing")); err != nil {
		t.Fatal(err)
	}
	tool, err := NewExecTool(workspace, true)
	if err != nil {
		t.Fatal(err)
	}
	return parent, workspace, tool
}

func runIn(tool *ExecTool, cwd, command string) *ToolResult {
	args := map[string]any{"action": "run", "command": command}
	if cwd != "" {
		args["cwd"] = cwd
	}
	return tool.Execute(context.Background(), args)
}

func wantBlocked(t *testing.T, tool *ExecTool, cwd, command string) {
	t.Helper()
	result := runIn(tool, cwd, command)
	if !strings.Contains(result.ForLLM, "blocked by safety guard") {
		t.Errorf("cwd=%q %q was not blocked: %s", cwd, command, strings.TrimSpace(result.ForLLM))
	}
}

func TestShellTool_LinksCannotLeadOut(t *testing.T) {
	parent, _, tool := linkedWorkspace(t)
	commands := []string{
		"cat out/secret.txt",
		"cd out ; cat secret.txt",
		"cd out && cat secret.txt",
		"cd ./out ; cat secret.txt",
		"ls out",
		"cat 'out/secret.txt'",
		"echo x > out/new.txt",
		"echo x >out/new.txt",
		"echo x > gone/new.txt",
		"mkdir gone",
		"git --git-dir=out status",
		"git -C out status",
		`"o"ut/secret.txt`,
		"cat repo/src/../../out/secret.txt",
	}
	if runtime.GOOS == "windows" {
		commands = append(commands,
			`type out\secret.txt`, `type .\out\secret.txt`, `type "out\secret.txt"`, `type OUT\secret.txt`,
			`type out.\secret.txt`, "type o`ut\\secret.txt", `echo x > out\new.txt`, `echo x > gone\new.txt`,
			`Get-Content -Path:out\secret.txt`, `Get-Content script.py,out\secret.txt`, `Set-Location out; type secret.txt`,
			`Push-Location -LiteralPath out; type secret.txt`, `cmd /c "type out\secret.txt"`, `cmd /c "cd out && type secret.txt"`,
			`cd repo; type ..\out\secret.txt`, `(cd out); type secret.txt`,
		)
	} else {
		commands = append(commands, "sh -c 'cd out; cat secret.txt'", "ls out/..", `cat o\ut/secret.txt`, "(cd out; cat secret.txt)")
	}
	for _, command := range commands {
		wantBlocked(t, tool, "", command)
	}
	for _, path := range []string{filepath.Join("outside", "new.txt"), "missing"} {
		if _, err := os.Stat(filepath.Join(parent, path)); err == nil {
			t.Errorf("%s was created outside", path)
		}
	}
}

func TestShellTool_CwdCannotLeadOut(t *testing.T) {
	parent, workspace, tool := linkedWorkspace(t)
	for _, cwd := range []string{
		"out", "./out", "gone", filepath.Join(workspace, "out"), filepath.Join(parent, "outside"), parent, "..",
	} {
		wantBlocked(t, tool, cwd, "cat secret.txt")
	}
	for _, cwd := range []string{"in", filepath.Join(workspace, "in"), "repo", workspace} {
		if result := runIn(tool, cwd, "echo fine"); !strings.Contains(result.ForLLM, "fine") {
			t.Errorf("cwd %q: %s", cwd, result.ForLLM)
		}
	}
}

// Links to single files need special rights on Windows, so those run elsewhere.
func TestShellTool_FileLinksCannotLeadOut(t *testing.T) {
	parent, workspace, tool := linkedWorkspace(t)
	linkDir(t, filepath.Join(parent, "outside", "secret.txt"), filepath.Join(workspace, "filelink"))
	linkDir(t, filepath.Join(parent, "outside", "later.txt"), filepath.Join(workspace, "dangling"))
	linkDir(t, "loop", filepath.Join(workspace, "loop"))
	linkDir(t, filepath.Join(workspace, "script.py"), filepath.Join(workspace, "good"))
	for _, command := range []string{
		"cat filelink", "cat ./filelink", "echo x > dangling", "echo x > ./dangling", "cat loop", "cd repo; cd ..; cat filelink",
	} {
		wantBlocked(t, tool, "", command)
	}
	if _, err := os.Stat(filepath.Join(parent, "outside", "later.txt")); err == nil {
		t.Error("a file was created outside")
	}
	if result := runIn(tool, "", "cat good"); !strings.Contains(result.ForLLM, "inside") {
		t.Errorf("a link that stays inside: %s", result.ForLLM)
	}
}

func TestShellTool_CdCannotLeaveTheWorkspace(t *testing.T) {
	_, _, tool := linkedWorkspace(t)
	commands := []string{
		"cd .. ; cat outside/secret.txt",
		"cd .. && cat outside/secret.txt",
		"cd ..",
		"cd repo ; cd .. ; cd .. ; ls",
		"cd nowhere ; cd .. ; ls",
		"cd '..' ; ls",
		"cd repo/src ; cd ../../.. ; ls",
		"cd / ; ls",
		"cd ~ ; ls",
		"ls ..",
		"pushd .. ; ls",
		"echo a | cat ; cd .. ; ls",
	}
	if runtime.GOOS == "windows" {
		commands = append(commands, `cd ..; type outside\secret.txt`, `cd \; dir`, `chdir ..; dir`, `sl ..; dir`,
			`Set-Location -Path ..; dir`, `cd C:\; dir`, `cmd /c "cd .. && dir"`, "cd ..\ndir", `type \Windows\win.ini`)
	}
	for _, command := range commands {
		wantBlocked(t, tool, "", command)
	}
	wantBlocked(t, tool, "repo", "cd .. ; cd .. ; ls")
}

// Commands that agents use every day. A guard that gets in their way is switched off.
func TestShellTool_EverydayCommandsStillWork(t *testing.T) {
	_, workspace, tool := linkedWorkspace(t)
	steps := []struct{ cwd, command, want string }{
		{"", "cd repo ; echo done ; cd ..", "done"},
		{"", "cd repo ; cd src ; cd .. ; cd .. ; cat script.py", "print"},
		{"", "cd repo/src ; cd ../.. ; echo done", "blocked"}, // "../" was never allowed
		{"repo", "cd .. ; cat script.py", "print"},
		{"repo/src", "cd .. ; cat v1.2.final.txt", "inside"},
		{"", "mkdir fresh ; cd fresh ; echo done ; cd .. ; ls", "script.py"},
		{"", "pushd repo ; popd ; cat script.py", "print"},
		{"", "cat in/demo/run.txt", "script ok"},
		{"", "cd in ; ls ; cd .. ; cat script.py", "print"},
		{"", `cat "repo/my file.txt"`, "inside"},
		{"", `cat 'repo/my file.txt'`, "inside"},
		{"", "cat repo/v1.2.final.txt", "inside"},
		{"", "echo v1.2.3 file.name.txt a..b main...dev", "v1.2.3"},
		{"", "echo https://example.com/a/../b?x=1", "blocked"}, // as before
		{"", "echo https://example.com/a/b?x=1#c git@github.com:me/repo.git", "example.com"},
		{"", "echo 'see cd .. and out of here'", "see cd"},
		{"", "echo x=1 a,b,c k:v @me", "x=1"},
		{"", "echo hi > repo/note.txt ; cat repo/note.txt", "hi"},
		{"", "python script.py", "inside"},
		{"", "python ./script.py --out=repo/src", "inside"},
		{"", "python -c \"print('a' + 'b')\"", "ab"},
		{"", "git --version", "git version"},
		{"", "git init -q repo ; cd repo ; git status --short ; git diff --stat ; cd ..", "file.txt"},
		{"", "git log --oneline main..dev", "fatal"},
		{"", "npm --version", "."},
		{"", "npm pkg get name --prefix repo ; echo done", "done"},
	}
	if runtime.GOOS == "windows" {
		steps = append(steps, []struct{ cwd, command, want string }{
			{"", `type repo\v1.2.final.txt`, "inside"},
			{"", `type "repo\my file.txt"`, "inside"},
			{"", `type .\in\demo\run.txt`, "script ok"},
			{"", `python .\script.py`, "inside"},
			{"", `Select-String -Path repo\v1.2.final.txt -Pattern '\w+side'`, "inside"},
			{"", `'a b' -split '\s'`, "a"},
			{"", `if (Test-Path repo) { cd repo; Get-ChildItem -Name }`, "my file.txt"},
			{"", `Get-ChildItem -Name | Where-Object { $_ -like '*.py' }`, "script.py"},
			{"", `cd repo; New-Item -ItemType Directory build | Out-Null; cd build; cd ..; cd ..; type script.py`, "print"},
		}...)
	} else {
		steps = append(steps, []struct{ cwd, command, want string }{
			{"", "cd repo && echo done && cd ..", "done"},
			{"", "(cd repo && ls) && cat script.py", "print"},
			{"", `cat repo/my\ file.txt`, "inside"},
			{"", "for f in repo/*.txt; do cat \"$f\"; done", "inside"},
			{"", "cat " + workspace + "/script.py", "print"},
		}...)
	}
	var running sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, step := range steps {
		if runtime.GOOS != "windows" && strings.HasPrefix(step.command, "pushd") {
			continue // sh has no pushd
		}
		program, _, _ := strings.Cut(step.command, " ")
		if program == "python" || program == "npm" {
			if _, err := exec.LookPath(program); err != nil {
				if msg := tool.guardCommand(step.command, workspace); msg != "" {
					t.Errorf("%q: %s", step.command, msg)
				}
				continue
			}
		}
		running.Add(1)
		go func() {
			defer running.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			if result := runIn(tool, step.cwd, step.command); !strings.Contains(result.ForLLM, step.want) {
				t.Errorf("cwd=%q %q: want %q, got: %s", step.cwd, step.command, step.want, strings.TrimSpace(result.ForLLM))
			}
		}()
	}
	running.Wait()
	// PowerShell 5.1 has no "&&", but the guard has to understand it.
	for _, command := range []string{"cd repo && npm test && cd ..", "git clone https://example.com/a/tool.git && cd tool && npm i && cd .."} {
		if msg := tool.guardCommand(command, workspace); msg != "" {
			t.Errorf("%q: %s", command, msg)
		}
	}
}
