package local

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// runFakeModule plays "python -m venv" and "python -m pip". Every call of pip is
// a line in pip.log of its environment.
func runFakeModule(module string, args []string) {
	fail := func(err error) {
		if err != nil {
			panic(err)
		}
	}
	switch module {
	case "venv":
		python := pythonIn(args[0])
		fail(os.MkdirAll(filepath.Dir(python), 0o755))
		data, err := os.ReadFile(os.Args[0])
		fail(err)
		fail(os.WriteFile(python, data, 0o755))
	case "pip":
		if pidFile := os.Getenv(stuckPipEnv); pidFile != "" {
			stickInPip(pidFile)
		}
		log := filepath.Join(filepath.Dir(filepath.Dir(os.Args[0])), "pip.log")
		file, err := os.OpenFile(log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		fail(err)
		_, err = file.WriteString(strings.Join(args, " ") + "\n")
		fail(err)
		fail(file.Close())
		if fileExists(log + ".fail") {
			os.Exit(1)
		}
	}
}

// stickInPip leaves a half-installed package behind and does not end. Like the
// real python.exe of a venv, this one starts the interpreter as a child.
func stickInPip(pidFile string) {
	if os.Getenv(childEnv) != "" {
		time.Sleep(10 * time.Minute)
		os.Exit(1)
	}
	half := filepath.Join(filepath.Dir(filepath.Dir(os.Args[0])), "half-installed")
	if err := os.WriteFile(half, nil, 0o644); err != nil {
		panic(err)
	}
	cmd := exec.Command(os.Args[0], os.Args[1:]...)
	cmd.Env = append(os.Environ(), childEnv+"=1")
	if err := cmd.Start(); err != nil {
		panic(err)
	}
	pids := fmt.Sprintln(os.Getpid(), cmd.Process.Pid)
	if err := os.WriteFile(pidFile+".new", []byte(pids), 0o644); err != nil {
		panic(err)
	}
	if err := os.Rename(pidFile+".new", pidFile); err != nil {
		panic(err)
	}
	_ = cmd.Wait()
	os.Exit(1)
}

func testPython() PythonInfo {
	return PythonInfo{Available: true, Executable: os.Args[0], Version: "3.13"}
}

func pipCalls(t *testing.T, env string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(env, "pip.log"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func TestNewVoiceGetsItsOwnEnvironment(t *testing.T) {
	m := NewManager(newRoot(t, "old"))
	t.Cleanup(m.StopAll)
	before, err := os.ReadDir(m.venvDir())
	if err != nil {
		t.Fatal(err)
	}

	env, err := m.ensurePythonEnv(t.Context(), testPython(), Recipe{ID: "new"})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(m.root, "venvs", environmentName("3.13")); env != want {
		t.Errorf("environment = %q, want %q", env, want)
	}
	calls := pipCalls(t, env)
	if len(calls) != 1 || !strings.Contains(calls[0], "--require-hashes") ||
		!strings.Contains(calls[0], "--only-binary :all:") {
		t.Errorf("pip calls = %q", calls)
	}
	after, err := os.ReadDir(m.venvDir())
	if err != nil || len(after) != len(before) {
		t.Errorf("the old environment has %d entries, had %d (%v)", len(after), len(before), err)
	}

	// The same lock file: nothing is installed again.
	if _, err := m.ensurePythonEnv(t.Context(), testPython(), Recipe{ID: "another"}); err != nil {
		t.Fatal(err)
	}
	if calls := pipCalls(t, env); len(calls) != 1 {
		t.Errorf("a finished environment was changed: %q", calls)
	}

	// The installed voice still starts with its own environment.
	use(t, m, "old")()
}

func TestUnfinishedEnvironmentIsBuiltAgain(t *testing.T) {
	m := NewManager(newRoot(t))
	env := filepath.Join(m.root, "venvs", environmentName("3.13"))
	if err := os.MkdirAll(env, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env, "pip.log.fail"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env, "leftover"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ensurePythonEnv(t.Context(), testPython(), Recipe{ID: "new"}); err != nil {
		t.Fatal(err)
	}
	if fileExists(filepath.Join(env, "leftover")) {
		t.Error("the unfinished environment was reused")
	}
}

func TestVoiceStartsWithTheEnvironmentInItsEntry(t *testing.T) {
	m := NewManager(newRoot(t, "voice"))
	t.Cleanup(m.StopAll)
	other := filepath.Join(m.root, "venvs", "other")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(m.venvDir(), other); err != nil {
		t.Fatal(err)
	}
	installed, _ := m.InstalledByID("voice")
	installed.Venv = other
	if err := m.saveRegistry(installed); err != nil {
		t.Fatal(err)
	}
	use(t, m, "voice")()
	installed, _ = m.InstalledByID("voice")
	if line, err := processCommandLine(installed.PID); err != nil || !strings.Contains(line, other) {
		t.Errorf("command line = %q, %v; want Python from %q", line, err, other)
	}
}

func TestEnvironmentNameFollowsTheLock(t *testing.T) {
	name := environmentName("3.13")
	if !regexp.MustCompile(`^py3\.13-[0-9a-f]{12}$`).MatchString(name) {
		t.Errorf("name = %q", name)
	}
	if environmentName("3.14") == name {
		t.Error("two Python versions share an environment")
	}
	old := requirementsLock
	t.Cleanup(func() { requirementsLock = old })
	requirementsLock = strings.Replace(old, "numpy==", "numpy==9", 1)
	if environmentName("3.13") == name {
		t.Error("another lock file uses the same environment")
	}
	requirementsLock = strings.ReplaceAll(old, "\n", "\r\n")
	if environmentName("3.13") != name {
		t.Error("the line endings of the lock file change the name")
	}
}

func TestLockPinsEveryPackage(t *testing.T) {
	entries := strings.Split(strings.ReplaceAll(requirementsLock, "\\\n", ""), "\n")
	names := map[string]bool{}
	for _, entry := range entries {
		if entry == "" || strings.HasPrefix(entry, "#") {
			continue
		}
		name, rest, ok := strings.Cut(entry, "==")
		if !ok || !strings.Contains(rest, "--hash=sha256:") {
			t.Errorf("not pinned with a hash: %.60s", entry)
		}
		names[name] = true
	}
	for _, name := range []string{"onnxruntime", "numpy", "setuptools"} {
		if !names[name] {
			t.Errorf("%s is missing", name)
		}
	}
}

func TestBuiltinRecipesArePinned(t *testing.T) {
	commit := regexp.MustCompile(`^[0-9a-f]{40}$`)
	for _, recipe := range Catalog() {
		if !commit.MatchString(recipe.Revision) {
			t.Errorf("%s: revision = %q", recipe.ID, recipe.Revision)
		}
		for _, file := range []string{recipe.ModelFile, recipe.ConfigFile} {
			if recipe.Checksums[file] == "" {
				t.Errorf("%s: no checksum for %s", recipe.ID, file)
			}
		}
		if recipe.PhonemizerSource != "" &&
			(!commit.MatchString(recipe.PhonemizerRevision) || !hex64Pattern.MatchString(recipe.PhonemizerSHA256)) {
			t.Errorf("%s: phonemizer is not pinned", recipe.ID)
		}
	}
}

func TestPhonemizerMustMatchItsHash(t *testing.T) {
	const revision = "0123456789012345678901234567890123456789"
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	for name, text := range map[string]string{"pkg-1/pyproject.toml": "[project]\n", "pkg-1/a.py": "x = 1\n"} {
		file, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/owner/pkg/archive/"+revision+".zip" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(archive.Bytes())
	}))
	t.Cleanup(server.Close)
	old := githubURL
	t.Cleanup(func() { githubURL = old })
	githubURL = server.URL

	m := NewManager(newRoot(t))
	recipe := Recipe{ID: "new", PhonemizerSource: "github:owner/pkg", PhonemizerRevision: revision}
	recipe.PhonemizerSHA256 = strings.Repeat("0", 64)
	if _, err := m.ensurePythonEnv(t.Context(), testPython(), recipe); err == nil ||
		!strings.Contains(err.Error(), "checksum mismatch") {
		t.Errorf("error = %v, want a checksum mismatch", err)
	}
	env := filepath.Join(m.root, "venvs", environmentName("3.13"))
	if calls := pipCalls(t, env); len(calls) != 1 {
		t.Errorf("a package with another hash was installed: %q", calls)
	}

	// printf 'x = 1\n' and '[project]\n', then the list as sha256sum prints it.
	recipe.PhonemizerSHA256 = "dd48e8e7b3a73b736d02513fa73c1657dc2a56cc0e18a8c63766fdd3d16723cc"
	if _, err := m.ensurePythonEnv(t.Context(), testPython(), recipe); err != nil {
		t.Fatal(err)
	}
	calls := pipCalls(t, env)
	if len(calls) != 2 {
		t.Fatalf("pip calls = %q", calls)
	}
	for _, flag := range []string{"--no-index", "--no-deps", "--no-build-isolation"} {
		if !strings.Contains(calls[1], flag) {
			t.Errorf("%s is missing in %q", flag, calls[1])
		}
	}
}

func TestDownloadsUseTheRevision(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if strings.HasPrefix(r.URL.Path, "/api/") {
			_, _ = w.Write([]byte(`[{"type":"file","path":"data/a.txt"},{"type":"file","path":"other.txt"}]`))
			return
		}
		_, _ = w.Write([]byte("text"))
	}))
	t.Cleanup(server.Close)
	old := huggingFaceURL
	t.Cleanup(func() { huggingFaceURL = old })
	huggingFaceURL = server.URL

	m := NewManager(t.TempDir())
	recipe := Recipe{ID: "new", HFRepo: "owner/repo", Revision: "abc", ExtraPrefixes: []string{"data/"}}
	if err := m.downloadExtras(context.Background(), recipe); err == nil {
		t.Error("a file without a checksum was accepted")
	}
	recipe.Checksums = map[string]string{
		"data/a.txt": "982d9e3eb996f559e633f4d194def3761d909f5a3b647d1a851fead67c32c9d1",
	}
	paths = nil
	if err := m.downloadExtras(context.Background(), recipe); err != nil {
		t.Fatal(err)
	}
	want := "/api/models/owner/repo/tree/abc /owner/repo/resolve/abc/data/a.txt"
	if got := strings.Join(paths, " "); got != want {
		t.Errorf("requests = %q, want %q", got, want)
	}
	recipe.Checksums["data/a.txt"] = strings.Repeat("0", 64)
	if err := m.downloadExtras(context.Background(), recipe); err == nil {
		t.Error("a changed file was accepted")
	}
}

func TestSupportedPythonVersions(t *testing.T) {
	for _, tc := range []struct {
		output  string
		problem string
	}{
		{"C:/py/python.exe\n3.11\n64\n", ""},
		{"C:/py/python.exe\r\n3.14\r\n64\r\n", ""},
		{"C:/py/python.exe\n3.10\n64\n", "Python 3.10 is not supported. Install 64-bit Python 3.11–3.14."},
		{"C:/py/python.exe\n3.15\n64\n", "Python 3.15 is not supported. Install 64-bit Python 3.11–3.14."},
		{"C:/py/python.exe\n3.13\n32\n", "32-bit Python 3.13 is not supported. Install 64-bit Python 3.11–3.14."},
	} {
		exe, version, problem := parsePython(tc.output)
		if exe != "C:/py/python.exe" || !strings.HasPrefix(version, "3.") || problem != tc.problem {
			t.Errorf("parsePython(%q) = %q, %q, %q", tc.output, exe, version, problem)
		}
	}
	if _, _, problem := parsePython("nonsense"); problem == "" {
		t.Error("unreadable output was accepted")
	}
}
