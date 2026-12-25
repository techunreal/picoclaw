package relaunch

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// These tests start this test program again as the new launcher. Nothing of PicoClaw
// runs, and every folder and port is their own.
const envRole = "PICOCLAW_RELAUNCH_TEST_ROLE"

const patience = time.Minute

func TestMain(m *testing.M) {
	if role := os.Getenv(envRole); role != "" {
		runRole(role)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// seen is what a started launcher finds.
type seen struct {
	Args     []string
	Home     string
	Dir      string
	Leftover string
	InJob    bool
}

func runRole(role string) {
	name, detail, _ := strings.Cut(role, ":")
	if runPlatformRole(name, detail) {
		return
	}
	if name == "dies" {
		os.Exit(3)
	}
	t := FromEnvironment()
	if t == nil {
		os.Exit(4)
	}
	switch name {
	case "fails":
		t.Failed("the port 80 is in use")
		return
	case "hangs":
		_, _ = io.Copy(io.Discard, t.conn) // until the old launcher ends it
		time.Sleep(patience)
		return
	}
	if err := t.WaitForPort(Plan{Port: 1234, ThisComputerOnly: true}); err != nil {
		os.Exit(5)
	}
	switch name {
	case "dies-late":
		os.Exit(6)
	case "fails-late":
		t.Failed("the password file is damaged")
		return
	}
	report(detail)
	t.Serving()
}

// report writes what this process sees; the name appears only with full content.
func report(path string) {
	dir, _ := os.Getwd()
	data, _ := json.Marshal(seen{
		Args: os.Args[1:], Home: os.Getenv("PICOCLAW_HOME"), Dir: dir,
		Leftover: os.Getenv(envAddress) + os.Getenv(envToken) + os.Getenv(envPort), InJob: insideJob(),
	})
	_ = os.WriteFile(path+".new", data, 0o600)
	_ = os.Rename(path+".new", path)
}

func readReport(t *testing.T, path string) seen {
	t.Helper()
	var got seen
	for deadline := time.Now().Add(patience); ; time.Sleep(20 * time.Millisecond) {
		data, err := os.ReadFile(path)
		if err == nil {
			if err = json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("the new launcher left no report: %v", err)
		}
	}
}

func testCommand(t *testing.T, role string, args ...string) Command {
	t.Helper()
	command, err := SameCommand(false)
	if err != nil {
		t.Fatal(err)
	}
	command.Args = args
	command.Env = append(command.Env, envRole+"="+role)
	return command
}

func TestNewLauncherGetsOptionsEnvironmentAndFolder(t *testing.T) {
	// PicoClaw's home and options with everything that is easy to lose.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "ev klasörü ğüş")
	args := []string{"-port", "18801", "-lang", "en", `C:\a b\"q"\config.json`, `ends with\`, "", "%PATH%"}
	out := filepath.Join(dir, "report.json")
	command := testCommand(t, "serves:"+out, args...)
	command.Dir = dir
	command.Env = append(command.Env, "PICOCLAW_HOME=C:\\wrong", "PICOCLAW_HOME="+home)

	successor, err := start(context.Background(), command, 1, patience, patience)
	if err != nil {
		t.Fatal(err)
	}
	if successor.Plan != (Plan{Port: 1234, ThisComputerOnly: true}) {
		t.Errorf("plan = %+v", successor.Plan)
	}
	if err := successor.HandOver(); err != nil {
		t.Fatal(err)
	}
	got := readReport(t, out)
	if !slices.Equal(got.Args, args) {
		t.Errorf("args = %q, want %q", got.Args, args)
	}
	if got.Home != home || got.Dir != dir {
		t.Errorf("home = %q, folder = %q, want %q and %q", got.Home, got.Dir, home, dir)
	}
	if got.Leftover != "" {
		t.Errorf("a program started by the launcher would inherit %q", got.Leftover)
	}
}

func TestSameCommandRepeatsThisProcess(t *testing.T) {
	t.Setenv("PICOCLAW_HOME", "somewhere")
	t.Setenv(envAddress, "127.0.0.1:1")
	command, err := SameCommand(true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(command.Args, os.Args[1:]) || !command.Console {
		t.Errorf("command = %+v", command)
	}
	if !slices.Contains(command.Env, "PICOCLAW_HOME=somewhere") {
		t.Error("PICOCLAW_HOME is lost")
	}
	if slices.ContainsFunc(command.Env, func(e string) bool { return strings.HasPrefix(e, envAddress) }) {
		t.Error("the address of an earlier restart is passed on")
	}
}

// Nothing of a new launcher that does not get ready may stay behind.
func TestNewLauncherThatDoesNotGetReady(t *testing.T) {
	for role, want := range map[string]string{
		"dies":  "ended while it was starting",
		"fails": "the port 80 is in use",
		"hangs": "did not get ready in time",
	} {
		t.Run(role, func(t *testing.T) {
			t.Parallel()
			timeout := patience
			if role == "hangs" {
				timeout = 3 * time.Second
			}
			_, err := start(context.Background(), testCommand(t, role), 1, timeout, patience)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want %q", err, want)
			}
		})
	}
}

func TestNewLauncherThatFailsAfterThePortIsFree(t *testing.T) {
	for role, want := range map[string]string{
		"dies-late":  "ended or did not open its page in time",
		"fails-late": "the password file is damaged",
	} {
		t.Run(role, func(t *testing.T) {
			t.Parallel()
			successor, err := start(context.Background(), testCommand(t, role), 1, patience, patience)
			if err != nil {
				t.Fatal(err)
			}
			if err := successor.HandOver(); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want %q", err, want)
			}
			select {
			case <-successor.process.exited():
			default:
				t.Error("the new launcher still runs")
			}
		})
	}
}

func TestProgramThatCannotBeStarted(t *testing.T) {
	command := testCommand(t, "serves")
	command.Exe = filepath.Join(t.TempDir(), "missing.exe")
	if _, err := start(context.Background(), command, 1, patience, patience); err == nil {
		t.Fatal("no error")
	}
}

// Another local program must not be able to answer for the new launcher.
func TestAnswerWithoutTheTokenIsIgnored(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	successor := &Successor{process: neverEnding{}}
	ready := make(chan error, 1)
	go func() { ready <- successor.waitUntilReady(context.Background(), listener, "right") }()

	stranger, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer stranger.Close()
	fmt.Fprintln(stranger, `{"token":"wrong","state":"ready","plan":{"port":1}}`)
	if _, err = stranger.Read(make([]byte, 1)); err == nil {
		t.Error("the stranger got an answer")
	}

	own, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer own.Close()
	fmt.Fprintln(own, `{"token":"right","state":"ready","plan":{"port":2}}`)
	if err := <-ready; err != nil {
		t.Fatal(err)
	}
	if successor.Plan.Port != 2 {
		t.Errorf("plan = %+v", successor.Plan)
	}
}

type neverEnding struct{}

func (neverEnding) pid() int                { return 0 }
func (neverEnding) exited() <-chan struct{} { return nil }
func (neverEnding) kill()                   {}

// A new launcher that loses the old one goes on: better this one than none.
func TestOldLauncherIsGone(t *testing.T) {
	t.Setenv(envAddress, "127.0.0.1:1")
	t.Setenv(envToken, "x")
	if FromEnvironment() != nil {
		t.Error("a takeover without an old launcher")
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	t.Setenv(envAddress, listener.Addr().String())
	t.Setenv(envToken, "x")
	takeover := FromEnvironment()
	if takeover == nil {
		t.Fatal("no takeover")
	}
	old, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	_ = old.Close()
	if err := takeover.WaitForPort(Plan{}); err != nil {
		t.Errorf("err = %v", err)
	}
}

func TestNormalStart(t *testing.T) {
	t.Setenv(envAddress, "")
	takeover := FromEnvironment()
	if takeover != nil {
		t.Fatal("a normal start waits for another launcher")
	}
	if err := takeover.WaitForPort(Plan{}); err != nil {
		t.Error(err)
	}
	takeover.Failed("x")
	takeover.Serving()
}
