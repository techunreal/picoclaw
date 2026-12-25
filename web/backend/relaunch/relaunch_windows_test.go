package relaunch

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func insideJob() bool {
	inside, err := inJob(windows.CurrentProcess())
	return err != nil || inside
}

// runPlatformRole plays an old launcher in a job that ends all of its programs. It
// starts the new one, hands over and ends.
func runPlatformRole(name, out string) bool {
	limits := map[string]uint32{
		"in-strict-job":    0,
		"in-breakaway-job": windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK,
		"in-silent-job":    windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK,
	}
	limit, ok := limits[name]
	if !ok {
		return false
	}
	fail := func(err error) {
		_ = os.WriteFile(out+".error", []byte(err.Error()), 0o600)
		os.Exit(7)
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		fail(err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | limit
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		fail(err)
	}
	if err = windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		fail(err)
	}
	command, err := SameCommand(false)
	if err != nil {
		fail(err)
	}
	command.Env = append(command.Env, envRole+"=serves:"+out)
	successor, err := start(context.Background(), command, 1, patience, patience)
	if err != nil {
		fail(err)
	}
	if err = successor.HandOver(); err != nil {
		fail(err)
	}
	_ = os.WriteFile(out+".method", []byte(successor.Method), 0o600)
	return true
}

// The new launcher must not be in the job of the old one, or it would end with it.
func TestNewLauncherLeavesTheJob(t *testing.T) {
	outer := insideJob() // the tests themselves can run in a job
	for role, want := range map[string]string{
		"in-breakaway-job": methodBreakaway,
		"in-silent-job":    methodDirect,
		"in-strict-job":    methodExplorer,
	} {
		t.Run(role, func(t *testing.T) {
			if explorer, err := openExplorer(); err != nil {
				if role == "in-strict-job" || outer {
					t.Skipf("needs the desktop's Explorer: %v", err)
				}
			} else {
				_ = windows.CloseHandle(explorer)
			}
			out := filepath.Join(t.TempDir(), "report.json")
			old := exec.Command(os.Args[0], "-port", "18801")
			old.Env = append(os.Environ(), envRole+"="+role+":"+out, "PICOCLAW_HOME=its own home")
			if text, err := old.CombinedOutput(); err != nil {
				reason, _ := os.ReadFile(out + ".error")
				t.Fatalf("%v: %s %s", err, reason, text)
			}
			got := readReport(t, out)
			if got.InJob {
				t.Error("the new launcher is still in a job")
			}
			if got.Home != "its own home" || !slices.Equal(got.Args, []string{"-port", "18801"}) {
				t.Errorf("home = %q, args = %q", got.Home, got.Args)
			}
			method, _ := os.ReadFile(out + ".method")
			// An outer job that does not let go leaves only Explorer.
			if string(method) != want && (!outer || string(method) != methodExplorer) {
				t.Errorf("started with %q, want %q", method, want)
			}
		})
	}
}

func TestStartMethods(t *testing.T) {
	for _, test := range []struct {
		inside bool
		limits uint32
		want   []string
	}{
		{false, 0, []string{methodDirect, methodExplorer}},
		{true, windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK, []string{methodDirect, methodExplorer}},
		{true, windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK, []string{methodBreakaway, methodExplorer}},
		{true, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE, []string{methodExplorer}},
	} {
		if got := startMethods(test.inside, test.limits); !slices.Equal(got, test.want) {
			t.Errorf("in a job %v, limits %x: %q, want %q", test.inside, test.limits, got, test.want)
		}
	}
}

// With other rights than Explorer the new launcher would get Explorer's.
func TestExplorerNeedsTheSameRights(t *testing.T) {
	own := windows.GetCurrentProcessToken()
	if err := sameRights(own, own); err != nil {
		t.Errorf("own rights: %v", err)
	}
	linked, err := own.GetLinkedToken()
	if err != nil {
		t.Skipf("this account has no administrator rights to compare with: %v", err)
	}
	defer linked.Close()
	if err := sameRights(own, linked); err == nil || !strings.Contains(err.Error(), "administrator") {
		t.Errorf("err = %v", err)
	}
}
