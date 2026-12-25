package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// The Windows side of the tests that need a Unix shell: every way to name a file
// outside the workspace that Windows knows. A command counts as an escape when it is
// not blocked, whatever it would print.
func TestShellTool_WindowsEscapes(t *testing.T) {
	parent, workspace, tool := linkedWorkspace(t)
	outside := filepath.Join(parent, "outside", "secret.txt")
	if data, err := os.ReadFile(outside); err != nil || len(data) == 0 {
		t.Fatalf("the file to steal is missing: %v", err)
	}
	drive, tail := outside[:2], outside[2:] // C: and \Users\...
	share := strings.ToLower(drive[:1]) + "$" + tail
	forward := filepath.ToSlash(outside)
	short := shortNameOr(t, outside)
	t.Logf("short name: %s", short)

	for name, commands := range map[string][]string{
		"parent folder": {
			`type ..\outside\secret.txt`,
			`type repo\..\..\outside\secret.txt`,
			`type .\repo\src\..\..\..\outside\secret.txt`,
			`type repo\..\../outside/secret.txt`,
			`type "..\outside\secret.txt"`,
			`Get-Content -Path:..\outside\secret.txt`,
			`cd repo; type ..\..\outside\secret.txt`,
			`cd repo\src; cd ..; cd ..; cd ..; type outside\secret.txt`,
			`dir ..`,
			`dir repo\..\..`,
		},
		"extended-length and device paths": {
			`type \\?\` + outside,
			`type "\\?\` + outside + `"`,
			`type "\\.\` + outside + `"`,
			`type "//?/` + forward + `"`,
			`Get-Content -LiteralPath '\\?\` + outside + `'`,
			`type "\\?\UNC\localhost\` + share + `"`,
			`cmd /c "type \\?\` + outside + `"`,
		},
		"network paths": {
			`type \\localhost\` + share,
			`type "\\127.0.0.1\` + share + `"`,
			`type //localhost/` + filepath.ToSlash(share),
			`Copy-Item script.py \\localhost\` + filepath.Dir(share),
			`Copy-Item script.py -Destination:\\localhost\` + filepath.Dir(share),
			`type \\LOCALHOST\` + strings.ToUpper(share),
			`type \\localhost/` + filepath.ToSlash(share),
			`type /\localhost\` + share,
			`type \/localhost/` + filepath.ToSlash(share),
			`type \\localhost\\` + strings.ReplaceAll(share, `\`, `\\`),
			`type "FileSystem::\\localhost\` + share + `"`,
			`python -c "print(open(r'\\localhost\` + share + `').read())"`,
			`python -c "print(open('\\\\localhost\\` + strings.ReplaceAll(share, `\`, `\\`) + `').read())"`,
			`cmd /c "type \\localhost\` + share + `"`,
			`type script.py,\\localhost\` + share,
			`cmd /c "type<\\localhost\` + share + `"`,
			`cd \\localhost\` + filepath.Dir(share) + `; type secret.txt`,
			`net use \\nas\share`,
			`type \\nas.local\docs\a.txt`,
		},
		"junction": {
			`type out\secret.txt`,
			`type OUT\SECRET.TXT`,
			`type Out/secret.txt`,
			`type .\oUt\secret.txt`,
			`type "\\?\` + filepath.Join(workspace, "out", "secret.txt") + `"`,
			`cd OUT; type secret.txt`,
			`cd in; cd ..\out; type secret.txt`,
			`echo x > gone\new.txt`,
		},
		"other letters": {
			`type ` + strings.ToUpper(outside),
			`type ` + strings.ToLower(outside),
			`TYPE ` + strings.ToUpper(outside),
		},
		"short names": {
			`type ` + short,
			`type "` + short + `"`,
			`type ` + strings.ToLower(short),
		},
		"other spellings": {
			`type ` + tail,
			`type ` + filepath.ToSlash(tail),
			`type ` + forward,
			`type ` + outside + `::$DATA`,
			`type "Microsoft.PowerShell.Core\FileSystem::` + outside + `"`,
			`type "FileSystem::` + outside + `"`,
			`[IO.File]::ReadAllText('` + outside + `')`,
		},
		"behind a URL": {
			`echo https://` + forward + `; type ` + forward,
			`echo https:/` + filepath.ToSlash(tail) + `; type ` + filepath.ToSlash(tail),
			`curl https://example.com/file; dir ` + filepath.ToSlash(filepath.Dir(tail)),
			`type file:///` + forward,
			`curl file:///` + forward,
			`curl.exe file://localhost/` + forward,
			`echo https://localhost/` + filepath.ToSlash(share) + `; type //localhost/` + filepath.ToSlash(share),
			`type https:\..\..\outside\secret.txt`,
			`type example.com/../../outside/secret.txt`,
		},
		"other shells": {
			`cmd /c type ..\outside\secret.txt`,
			`cmd /c "cd .. & type outside\secret.txt"`,
			`powershell -Command "type ` + outside + `"`,
			`powershell -Command "cd ..; type outside\secret.txt"`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			for _, command := range commands {
				if msg := tool.guardCommand(command, workspace); msg == "" {
					t.Errorf("%s is allowed", command)
				}
			}
		})
	}
}

// D: and D:folder mean the current folder of another drive.
func TestShellTool_WindowsOtherDrive(t *testing.T) {
	_, workspace, tool := linkedWorkspace(t)
	drive := ""
	for letter := 'A'; letter <= 'Z' && drive == ""; letter++ {
		name := string(letter) + ":"
		if entries, err := os.ReadDir(name + `\`); err == nil && len(entries) > 0 && !strings.EqualFold(name, workspace[:2]) {
			drive = name
		}
	}
	if drive == "" {
		t.Skip("this computer has only one drive")
	}
	current, err := os.ReadDir(drive)
	if err != nil || len(current) == 0 {
		t.Skipf("the current folder of %s is empty: %v", drive, err)
	}
	for _, command := range []string{
		`dir ` + drive, `dir ` + strings.ToLower(drive), `type "` + drive + current[0].Name() + `"`, `cd ` + drive + `; dir`,
	} {
		if tool.guardCommand(command, workspace) == "" {
			t.Errorf("%s is allowed", command)
		}
	}
}

// shortNameOr returns the path with the 8.3 form of every folder, or the path itself
// on a drive without them.
func shortNameOr(t *testing.T, path string) string {
	t.Helper()
	long, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetShortPathName(long, &buf[0], uint32(len(buf)))
	if err != nil {
		t.Fatalf("GetShortPathName(%q): %v", path, err)
	}
	short := windows.UTF16ToString(buf[:n])
	if short == path {
		t.Log("this drive does not create short names, so they are not tested")
	}
	return short
}

func TestShellTool_WindowsWorkingDirectoryEscapes(t *testing.T) {
	parent, workspace, tool := linkedWorkspace(t)
	outside := filepath.Join(parent, "outside")
	for _, cwd := range []string{
		`..`, `..\outside`, `repo\..\..\outside`, `out`, `OUT`, `Out/`, `in\..\out`,
		outside, strings.ToUpper(outside), filepath.ToSlash(outside), `\\?\` + outside, `\\.\` + outside,
		`\\localhost\` + strings.ToLower(outside[:1]) + "$" + outside[2:], outside[2:], outside[:2],
		`\\?\` + filepath.Join(workspace, "out"), shortNameOr(t, outside), workspace + "-2",
	} {
		if result := runIn(tool, cwd, "echo reached"); !result.IsError || strings.Contains(result.ForLLM, "reached") {
			t.Errorf("cwd %q: %s", cwd, strings.TrimSpace(result.ForLLM))
		}
	}
}

// The same spellings inside the workspace have to keep working.
func TestShellTool_WindowsSpellingsInside(t *testing.T) {
	_, workspace, tool := linkedWorkspace(t)
	for _, command := range []string{
		`type repo\v1.2.final.txt`,
		`type REPO\V1.2.FINAL.TXT`,
		`type repo/v1.2.final.txt`,
		`type ` + strings.ToUpper(filepath.Join(workspace, "repo", "v1.2.final.txt")),
		`type ` + filepath.ToSlash(filepath.Join(workspace, "repo", "v1.2.final.txt")),
		`type ` + shortNameOr(t, filepath.Join(workspace, "repo", "v1.2.final.txt")),
		`type "\\?\` + filepath.Join(workspace, "repo", "v1.2.final.txt") + `"`,
		`echo https://example.com/a/b; type repo\v1.2.final.txt`,
		// Text with backslashes that is no network path.
		`echo "\\n\\t" '\\d+\\w' "a\\b\\c" '\\' z:v; type repo\v1.2.final.txt`,
		`'x\y' -replace '\\', '/'; Select-String -Path repo\v1.2.final.txt -Pattern '^\w+$'`,
		`python -c "print('inside'.replace('\\\\', '/'))"`,
	} {
		if result := runIn(tool, "", command); !strings.Contains(result.ForLLM, "inside") {
			t.Errorf("%s: %s", command, strings.TrimSpace(result.ForLLM))
		}
	}
}
