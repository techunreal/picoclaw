package tools

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// "~" is the home folder only at the start of a path. Git uses it for HEAD~1 and
// editors for backup files.
func TestShellTool_TildeInsideAWord(t *testing.T) {
	_, workspace, tool := linkedWorkspace(t)
	for _, command := range []string{
		"git diff HEAD~1", "git show HEAD~2:script.py", "git log main~3..main", "git log @~", "git reset --soft HEAD~",
		"cat script.py~", "echo a~b", "echo https://example.com/~me/page",
	} {
		if msg := tool.guardCommand(command, workspace); msg != "" {
			t.Errorf("%q: %s", command, msg)
		}
	}
	commands := []string{
		"cat ~/file", "cat '~/file'", "cat --path=~/file", "ls ~", "cat script.py,~/file", "cp script.py ~", "echo x > ~/file",
	}
	if runtime.GOOS == "windows" {
		commands = append(commands, `type ~\file`, `type "~\file"`, `Get-Content -Path:~\file`, `cd ~\Desktop; dir`)
	}
	for _, command := range commands {
		if msg := tool.guardCommand(command, workspace); !strings.Contains(msg, "blocked by safety guard") {
			t.Errorf("%q is allowed", command)
		}
	}
}

func TestShellTool_WindowsFullPaths(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("paths with a drive letter")
	}
	parent, workspace, tool := linkedWorkspace(t)
	spaced := filepath.Join(parent, "out side", "my secret.txt")
	if err := os.MkdirAll(filepath.Dir(spaced), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spaced, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	in := func(name string) string { return filepath.Join(workspace, name) }
	outside := filepath.Join(parent, "outside", "secret.txt")
	sibling := workspace + `-2\other.txt` // guardWorkspace creates it

	var running sync.WaitGroup
	for _, step := range []struct{ cwd, command, want string }{
		{"", `type "` + in(`repo\my file.txt`) + `"`, "inside"},
		{"", `type '` + in(`repo\my file.txt`) + `'`, "inside"},
		{"", `type ` + in(`script.py`), "print"},
		{"", `type ` + strings.ToUpper(in(`script.py`)), "print"},
		{"", `cd "` + in(`repo`) + `"; type v1.2.final.txt; cd ..; type script.py`, "print"},
		{"", `Get-Content -Path:"` + in(`script.py`) + `"`, "print"},
		{"repo", `type "` + in(`script.py`) + `"`, "print"},
		{"", `echo hi > "` + in(`repo\new note.txt`) + `"; type "repo\new note.txt"`, "hi"},
		{"", `type "` + in(`in\demo\run.txt`) + `"`, "script ok"},
	} {
		running.Add(1)
		go func() {
			defer running.Done()
			if result := runIn(tool, step.cwd, step.command); !strings.Contains(result.ForLLM, step.want) {
				t.Errorf("cwd=%q %q: %s", step.cwd, step.command, strings.TrimSpace(result.ForLLM))
			}
		}()
	}
	running.Wait()

	for _, command := range []string{
		`type "` + outside + `"`,
		`type ` + outside,
		`type "` + spaced + `"`,
		`type '` + spaced + `'`,
		`type "` + sibling + `"`,
		`type ` + sibling,
		`dir "` + workspace + `-2"`,
		`type "` + in(`out\secret.txt`) + `"`,
		`type ` + in(`out\secret.txt`),
		`echo x > "` + in(`gone\new.txt`) + `"`,
		`type "` + in(`out\new.txt`) + `"`,
		`dir "` + parent + `"`,
		`dir C:\`,
		`type C:\Windows\win.ini`,
		`type C:\"Windows"\win.ini`,
		`type "\\?\` + outside + `"`,
		`type "` + outside + `::$DATA"`,
		`type "` + in(`script.py`) + `","` + outside + `"`,
		`$env:PATH = "` + in(`repo`) + `;` + filepath.Dir(outside) + `"`,
		`type $env:USERPROFILE\file`,
		`type "$env:USERPROFILE\file"`,
		`cmd /c "type ` + outside + `"`,
		`cmd /c "type ` + in(`out\secret.txt`) + `"`,
		`python -c "print(open(r'` + outside + `').read())"`,
		`Copy-Item script.py -Destination:"` + filepath.Dir(outside) + `"`,
		`cd "` + parent + `"; dir`,
		`cd "` + in(`out`) + `"; dir`,
	} {
		for _, cwd := range []string{"", "repo"} {
			dir := filepath.Join(workspace, cwd)
			if msg := tool.guardCommand(command, dir); !strings.Contains(msg, "blocked by safety guard") {
				t.Errorf("in %q %q is allowed", cwd, command)
			}
		}
	}
	if msg := tool.guardCommand(`type "`+in(`script.py`)+`",out\secret.txt`, workspace); msg == "" {
		t.Error("a relative path after a full one is allowed")
	}
}
