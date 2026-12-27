package local

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/sipeed/picoclaw/pkg/filelock"
)

// requirementsLock pins every Python package with the hashes of its files. It
// covers the supported Python versions; see scripts/update-tts-lock.py.
//
//go:embed requirements.lock
var requirementsLock string

const (
	oldestPythonMinor = 11
	newestPythonMinor = 14
	supportedPython   = "64-bit Python 3.11–3.14"
)

// detectPythonScript prints what parsePython reads.
const detectPythonScript = "import sys; print(sys.executable); print('%d.%d' % sys.version_info[:2]); " +
	"print(64 if sys.maxsize > 2**32 else 32)"

func detectPython() PythonInfo {
	var candidates [][]string
	if isWindows() {
		candidates = append(candidates, []string{"py", "-3"})
	}
	candidates = append(candidates, []string{"python3"}, []string{"python"})
	// The default Python may be too new while another one is installed as well.
	for minor := newestPythonMinor; minor >= oldestPythonMinor; minor-- {
		if isWindows() {
			candidates = append(candidates, []string{"py", fmt.Sprintf("-3.%d", minor)})
		} else {
			candidates = append(candidates, []string{fmt.Sprintf("python3.%d", minor)})
		}
	}

	message := ""
	for _, candidate := range candidates {
		exe, err := exec.LookPath(candidate[0])
		if err != nil {
			continue
		}
		out, err := hiddenCommand(exe, append(candidate[1:len(candidate):len(candidate)], "-c", detectPythonScript)...).Output()
		if err != nil {
			continue
		}
		pythonExe, version, problem := parsePython(string(out))
		if problem != "" {
			if message == "" {
				message = problem
			}
			continue
		}
		pip := hiddenCommand(pythonExe, "-m", "pip", "--version").Run() == nil
		venv := hiddenCommand(pythonExe, "-c", "import venv, ensurepip").Run() == nil
		return PythonInfo{
			Available:  pip && venv,
			Executable: pythonExe,
			Version:    version,
			Pip:        pip,
			Venv:       venv,
			Message:    pythonAvailabilityMessage(pip, venv),
		}
	}
	if message == "" {
		message = "Python was not found. Install " + supportedPython + "."
	}
	return PythonInfo{Message: message}
}

// parsePython reads the output of detectPythonScript. The problem is empty when
// new voices can be installed with this Python.
func parsePython(output string) (exe, version, problem string) {
	lines := strings.Fields(strings.ReplaceAll(output, " ", "\x00"))
	if len(lines) != 3 {
		return "", "", "Python did not report its version. Install " + supportedPython + "."
	}
	exe, version = strings.ReplaceAll(lines[0], "\x00", " "), lines[1]
	major, minorText, _ := strings.Cut(version, ".")
	minor, err := strconv.Atoi(minorText)
	name := "Python " + version
	if lines[2] != "64" {
		name = "32-bit " + name
	}
	if err != nil || major != "3" || minor < oldestPythonMinor || minor > newestPythonMinor || lines[2] != "64" {
		return exe, version, name + " is not supported. Install " + supportedPython + "."
	}
	return exe, version, ""
}

func pythonIn(environment string) string {
	if isWindows() {
		return filepath.Join(environment, "Scripts", "python.exe")
	}
	return filepath.Join(environment, "bin", "python")
}

// pythonFor returns the Python that the voice was installed with.
func (m *Manager) pythonFor(installed Installed) string {
	if strings.TrimSpace(installed.Venv) == "" {
		return pythonIn(m.venvDir())
	}
	return pythonIn(installed.Venv)
}

// environmentName is different for every set of packages. A new lock file thus
// gets a new environment, and the installed voices keep theirs unchanged.
func environmentName(pythonVersion string) string {
	pins := []string{strings.ReplaceAll(requirementsLock, "\r", "")}
	for _, recipe := range Catalog() {
		if recipe.PhonemizerSource != "" {
			pins = append(pins, recipe.PhonemizerSource+"@"+recipe.PhonemizerRevision+" "+recipe.PhonemizerSHA256)
		}
	}
	sort.Strings(pins[1:])
	sum := sha256.Sum256([]byte(strings.Join(pins, "\n")))
	return "py" + pythonVersion + "-" + hex.EncodeToString(sum[:6])
}

// ensurePythonEnv returns the environment for a new voice. Voices with the same
// packages share one. The environments of other versions, also <root>/venv of
// the versions before 0.1.68, are never changed.
func (m *Manager) ensurePythonEnv(ctx context.Context, python PythonInfo, recipe Recipe) (string, error) {
	const task = "_install" // not a valid voice ID
	lock, err := filelock.Wait(ctx, m.runPath(task, "start"), false)
	if err != nil {
		return "", err
	}
	defer lock.Unlock()
	group, err := m.newGroup(task)
	if err != nil {
		return "", err
	}
	defer m.leave(task)

	env := filepath.Join(m.root, "venvs", environmentName(python.Version))
	pip := func(args ...string) error {
		args = append([]string{"-m", "pip", "install", "--disable-pip-version-check"}, args...)
		out, err := runInGroup(group, exec.CommandContext(ctx, pythonIn(env), args...))
		if err != nil {
			return fmt.Errorf("could not install the Python packages: %w: %s", err, tail(string(out)))
		}
		return nil
	}

	packagesDone := filepath.Join(env, "picoclaw-packages")
	if _, err := os.Stat(packagesDone); err != nil {
		if m.environmentInUse(env) {
			return "", fmt.Errorf("the Python environment of installed voices is incomplete: %s", env)
		}
		// Whatever an interrupted installation left behind.
		if err := removeFolder(env); err != nil {
			return "", err
		}
		cmd := exec.CommandContext(ctx, python.Executable, "-m", "venv", env)
		if out, err := runInGroup(group, cmd); err != nil {
			return "", fmt.Errorf("could not create Python venv: %w: %s", err, tail(string(out)))
		}
		m.setStatus("python", "Installing Python packages", 45)
		requirements := filepath.Join(env, "requirements.lock")
		if err := os.WriteFile(requirements, []byte(requirementsLock), 0o644); err != nil {
			return "", err
		}
		if err := pip("--require-hashes", "--only-binary", ":all:", "-r", requirements); err != nil {
			return "", err
		}
		if err := os.WriteFile(packagesDone, nil, 0o644); err != nil {
			return "", err
		}
	}

	if strings.TrimSpace(recipe.PhonemizerSource) == "" {
		return env, nil
	}
	if !hex64Pattern.MatchString(recipe.PhonemizerSHA256) {
		return "", fmt.Errorf("the phonemizer of %s has no checksum", recipe.ID)
	}
	phonemizerDone := filepath.Join(env, "picoclaw-phonemizer-"+recipe.PhonemizerSHA256[:12])
	if _, err := os.Stat(phonemizerDone); err == nil {
		return env, nil
	}
	m.setStatus("python", "Installing phonemizer", 60)
	source, tmpDir, err := m.downloadPhonemizerPackage(ctx, recipe)
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)
	// Everything it needs is in the lock file, also the tool that builds it.
	if err := pip("--no-index", "--no-deps", "--no-build-isolation", source); err != nil {
		return "", err
	}
	return env, os.WriteFile(phonemizerDone, nil, 0o644)
}

func (m *Manager) environmentInUse(env string) bool {
	for _, installed := range m.Installed() {
		if strings.EqualFold(filepath.Clean(installed.Venv), filepath.Clean(env)) {
			return true
		}
	}
	return false
}

// downloadPhonemizerPackage returns the folder with the checked package and the
// temporary folder that the caller has to delete.
func (m *Manager) downloadPhonemizerPackage(
	ctx context.Context,
	recipe Recipe,
) (packageDir, tmpDir string, err error) {
	source := strings.TrimSpace(recipe.PhonemizerSource)
	kind, ref, ok := strings.Cut(source, ":")
	if !ok || ref == "" || recipe.PhonemizerRevision == "" {
		return "", "", fmt.Errorf("invalid phonemizer source %q", source)
	}
	tmpDir, err = os.MkdirTemp(m.root, "phonemizer-*")
	if err != nil {
		return "", "", err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(tmpDir)
		}
	}()
	extractDir := filepath.Join(tmpDir, "src")
	switch kind {
	case "hf":
		err = downloadRepo(ctx, ref, recipe.PhonemizerRevision, extractDir)
	case "github":
		zipPath := filepath.Join(tmpDir, "package.zip")
		err = downloadFile(ctx, githubURL+"/"+ref+"/archive/"+recipe.PhonemizerRevision+".zip", zipPath)
		if err == nil {
			err = unzip(zipPath, extractDir)
		}
	default:
		err = fmt.Errorf("unsupported phonemizer source %q", source)
	}
	if err != nil {
		return "", "", err
	}
	packageDir, ok = findPackageDir(extractDir)
	if !ok {
		return "", "", errors.New("phonemizer package layout was not recognized")
	}
	got, err := folderSHA256(packageDir)
	if err != nil {
		return "", "", err
	}
	if !strings.EqualFold(got, recipe.PhonemizerSHA256) {
		return "", "", fmt.Errorf("checksum mismatch for the phonemizer %s: got %s", ref, got)
	}
	return packageDir, tmpDir, nil
}

// folderSHA256 is the hash of the list that sha256sum prints for all files below
// dir, sorted by path. Unlike the hash of a GitHub archive it does not depend on
// how the files were packed.
func folderSHA256(dir string) (string, error) {
	hashes := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		hashes[filepath.ToSlash(rel)] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		return "", err
	}
	paths := make([]string, 0, len(hashes))
	for path := range hashes {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	list := sha256.New()
	for _, path := range paths {
		fmt.Fprintf(list, "%s  %s\n", hashes[path], path)
	}
	return hex.EncodeToString(list.Sum(nil)), nil
}
