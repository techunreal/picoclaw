package netbindtest

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	envMark  = "PICOCLAW_RERUN_MARK"
	markSize = 16
)

// TestCopy is what the other tests run in a copy. It does not listen, so Windows adds no
// rule for the folders of these tests.
func TestCopy(t *testing.T) {
	if os.Getenv(envTest) == "" {
		t.Skip("only runs in a copy")
	}
	if Rerun(t) {
		t.Fatal("a copy must not start another one")
	}
	switch mark := os.Getenv(envMark); mark {
	case "":
	case "fail":
		t.Error("told to fail")
	case "fail late":
		t.Cleanup(func() { t.Error("told to fail while cleaning up") })
	case "skip":
		t.Skip("told to skip")
	default:
		// The program has to be the one of this run, also when others run at the same time.
		if got := endOf(t, os.Args[0]); got != mark {
			t.Errorf("the program ends with %q, want %q", got, mark)
		}
	}
}

func endOf(t *testing.T, path string) string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.Seek(-markSize, io.SeekEnd); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestTheCopyHasToRunTheTest(t *testing.T) {
	for _, test := range []struct{ name, run, mark, want string }{
		{"passes", "TestCopy", "", ""},
		{"fails", "TestCopy", "fail", "exit status 1"},
		{"fails while cleaning up", "TestCopy", "fail late", "exit status 1"},
		{"is skipped", "TestCopy", "skip", "did not run to its end"},
		{"does not exist", "TestNoSuchTest", "", "did not run to its end"},
		{"is a subtest", "TestCopy/part", "", "subtest"},
	} {
		t.Run(test.name, func(t *testing.T) {
			folder := t.TempDir()
			output, err := runCopy(os.Args[0], folder, test.run, t.TempDir(),
				time.Now().Add(time.Minute), envMark+"="+test.mark)
			if got := fmt.Sprint(err); (test.want == "") != (err == nil) || !strings.Contains(got, test.want) && err != nil {
				t.Errorf("error %q, want %q\n%s", got, test.want, output)
			}
			if _, err := os.Stat(filepath.Join(folder, programName)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the copy is still there: %v", err)
			}
		})
	}
}

func TestRunsAtTheSameTimeDoNotDisturbEachOther(t *testing.T) {
	program, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	folder, sources := t.TempDir(), t.TempDir()
	var runs sync.WaitGroup
	for i := range 6 {
		// Different programs, as two packages or two versions of the code would be.
		mark := fmt.Sprintf("%0*d", markSize, i)
		source := filepath.Join(sources, mark+".exe")
		if err := os.WriteFile(source, append(bytes.Clone(program), mark...), 0o700); err != nil {
			t.Fatal(err)
		}
		scratch := t.TempDir()
		runs.Go(func() {
			for range 3 {
				output, err := runCopy(source, folder, "TestCopy", scratch,
					time.Now().Add(2*time.Minute), envMark+"="+mark)
				if err != nil {
					t.Errorf("run %s: %v\n%s", mark, err, output)
				}
			}
		})
	}
	runs.Wait()
}

func TestWaitsForAProgramThatIsStillThere(t *testing.T) {
	folder := t.TempDir()
	// As after a run that was killed: the old copy is open, the lock is free.
	left, err := os.Create(filepath.Join(folder, programName))
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	scratch := t.TempDir()
	go func() {
		output, err := runCopy(os.Args[0], folder, "TestCopy", scratch, time.Now().Add(time.Minute))
		if err != nil {
			err = fmt.Errorf("%w\n%s", err, output)
		}
		result <- err
	}()
	// Copying works while another program has the file open, starting it does not. Both have
	// to wait, so the file stays open for a while after it was copied.
	program, err := os.Stat(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	var copied <-chan time.Time
	for open := true; open; {
		if info, err := left.Stat(); err != nil {
			t.Fatal(err)
		} else if copied == nil && info.Size() == program.Size() {
			copied = time.After(500 * time.Millisecond)
		}
		select {
		case err := <-result:
			t.Fatalf("the run did not wait: %v", err)
		case <-copied:
			open = false
		case <-time.After(5 * time.Millisecond):
		}
	}
	if err := left.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}

	unlock, err := lock(t.Context(), filepath.Join(folder, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err := runCopy(os.Args[0], folder, "TestCopy", t.TempDir(), time.Now().Add(200*time.Millisecond)); err == nil ||
		!strings.Contains(err.Error(), "another run does not finish") {
		t.Fatalf("a run that never gets its turn: %v", err)
	}
}
