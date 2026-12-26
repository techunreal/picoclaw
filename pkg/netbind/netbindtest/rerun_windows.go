package netbindtest

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const (
	folderName  = "picoclaw-tests"
	programName = "listen.test.exe"

	envTest  = "PICOCLAW_RERUN_TEST"
	envProof = "PICOCLAW_RERUN_PROOF"
	envToken = "PICOCLAW_RERUN_TOKEN"

	// patience is for a test without a deadline. Other runs may have to finish first.
	patience = 5 * time.Minute
)

// Rerun runs the calling test in a copy of this test program that always has the same
// path. It returns true when that is done, and false in the copy, where the test has to
// go on. All packages share the path. On CI the test runs in place: nobody keeps the
// firewall rules of that computer.
func Rerun(t *testing.T) (done bool) {
	t.Helper()
	if name := os.Getenv(envTest); name != "" {
		if name != t.Name() {
			t.Fatalf("this copy was started for %s", name)
		}
		// Registered first, so it runs after everything else that the test cleans up.
		t.Cleanup(func() {
			if t.Failed() || t.Skipped() {
				return
			}
			if err := os.WriteFile(os.Getenv(envProof), []byte(os.Getenv(envToken)), 0o600); err != nil {
				t.Errorf("cannot report the result: %v", err)
			}
		})
		return false
	}
	if os.Getenv("CI") != "" {
		return false
	}

	deadline := time.Now().Add(patience)
	if limit, ok := t.Deadline(); ok {
		// Early enough to still show what the copy wrote.
		deadline = limit.Add(-5 * time.Second)
	}
	source, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(os.TempDir(), folderName)
	output, err := runCopy(source, folder, t.Name(), t.TempDir(), deadline)
	if err != nil {
		t.Fatalf("in %s: %v\n%s", filepath.Join(folder, programName), err, output)
	}
	return true
}

// runCopy copies a test program into the folder and runs one of its tests there. It only
// succeeds when that test ran to its end and passed. One run at a time uses the folder.
func runCopy(source, folder, test, scratch string, deadline time.Time, env ...string) ([]byte, error) {
	if strings.Contains(test, "/") {
		return nil, fmt.Errorf("%s is a subtest; call Rerun from the test itself", test)
	}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return nil, err
	}
	unlock, err := lock(ctx, filepath.Join(folder, "lock"))
	if err != nil {
		return nil, fmt.Errorf("another run does not finish: %w", err)
	}
	defer unlock()

	program := filepath.Join(folder, programName)
	// Now only something that is left or looks at the new file can be in the way.
	inUse, cancelInUse := context.WithTimeout(ctx, time.Minute)
	defer cancelInUse()
	if err := whileInUse(inUse, func() error { return copyFile(source, program) }); err != nil {
		return nil, err
	}
	// The firewall rules belong to the path, so the file itself does not have to stay.
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = whileInUse(cleanup, func() error { return os.Remove(program) })
	}()

	token, proof := rand.Text(), filepath.Join(scratch, "passed")
	var output []byte
	err = whileInUse(inUse, func() (err error) {
		cmd := exec.CommandContext(ctx, program, "-test.v", "-test.count=1",
			"-test.run=^"+regexp.QuoteMeta(test)+"$")
		cmd.Env = append(os.Environ(), envTest+"="+test, envProof+"="+proof, envToken+"="+token)
		cmd.Env = append(cmd.Env, env...)
		cmd.WaitDelay = 5 * time.Second
		output, err = cmd.CombinedOutput()
		return err
	})
	if err != nil {
		return output, err
	}
	// "no tests to run" and a skipped test also end without an error.
	if got, err := os.ReadFile(proof); err != nil || !bytes.Equal(got, []byte(token)) {
		return output, fmt.Errorf("%s did not run to its end in the copy", test)
	}
	return output, nil
}

// lock waits until no other run, also of another program, has the file. Windows gives it
// back when a run is killed.
func lock(ctx context.Context, path string) (unlock func(), err error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	err = whileInUse(ctx, func() error {
		return windows.LockFileEx(windows.Handle(file.Fd()),
			windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
	})
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return func() { _ = file.Close() }, nil
}

// whileInUse repeats an action as long as another program has the file open: a copy that
// was left by a killed run, or a virus scanner.
func whileInUse(ctx context.Context, action func() error) error {
	for {
		err := action()
		if err == nil || !(errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
			errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
			errors.Is(err, windows.ERROR_USER_MAPPED_FILE) || errors.Is(err, windows.ERROR_IO_PENDING)) {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", ctx.Err(), err)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func copyFile(from, to string) error {
	source, err := os.Open(from)
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := os.Create(to)
	if err != nil {
		return err
	}
	_, err = io.Copy(target, source)
	return errors.Join(err, target.Close())
}
