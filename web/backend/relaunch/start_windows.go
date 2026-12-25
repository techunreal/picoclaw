package relaunch

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The ways to start a program that does not end together with this launcher, in the
// order in which they are tried. Naming Explorer as the parent is what malware does
// too, so it is the last resort.
const (
	methodDirect    = "direct"    // this launcher is in no job, or its job lets children go
	methodBreakaway = "breakaway" // the job allows CREATE_BREAKAWAY_FROM_JOB
	methodExplorer  = "explorer"  // Explorer as the parent
)

var procIsProcessInJob = windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")

type windowsProcess struct {
	id     uint32
	handle windows.Handle
	done   chan struct{}
	once   sync.Once
}

func (p *windowsProcess) pid() int { return int(p.id) }

func (p *windowsProcess) exited() <-chan struct{} {
	p.once.Do(func() {
		p.done = make(chan struct{})
		go func() {
			_, _ = windows.WaitForSingleObject(p.handle, windows.INFINITE)
			close(p.done)
		}()
	})
	return p.done
}

func (p *windowsProcess) kill() { _ = windows.TerminateProcess(p.handle, 1) }

func inJob(process windows.Handle) (bool, error) {
	var result int32
	ok, _, err := procIsProcessInJob.Call(uintptr(process), 0, uintptr(unsafe.Pointer(&result)))
	if ok == 0 {
		return false, fmt.Errorf("IsProcessInJob: %w", err)
	}
	return result != 0, nil
}

// jobLimits returns the limit flags of the innermost job of this process.
func jobLimits() (uint32, error) {
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	err := windows.QueryInformationJobObject(0, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil)
	return info.BasicLimitInformation.LimitFlags, err
}

func startMethods(insideJob bool, limits uint32) []string {
	switch {
	case !insideJob, limits&windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK != 0:
		return []string{methodDirect, methodExplorer}
	case limits&windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK != 0:
		return []string{methodBreakaway, methodExplorer}
	default:
		return []string{methodExplorer}
	}
}

func startDetached(command Command) (process, string, error) {
	insideJob, err := inJob(windows.CurrentProcess())
	if err != nil {
		return nil, "", err
	}
	var limits uint32
	if insideJob {
		if limits, err = jobLimits(); err != nil {
			limits = 0
		}
	}
	var failures []string
	for _, method := range startMethods(insideJob, limits) {
		started, err := startWith(method, command)
		if err == nil {
			return started, method, nil
		}
		failures = append(failures, method+": "+err.Error())
	}
	return nil, "", errors.New(strings.Join(failures, "; "))
}

func startWith(method string, command Command) (process, error) {
	exe, err := windows.UTF16PtrFromString(command.Exe)
	if err != nil {
		return nil, err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{command.Exe}, command.Args...)))
	if err != nil {
		return nil, err
	}
	dir, err := windows.UTF16PtrFromString(command.Dir)
	if err != nil {
		return nil, err
	}
	env, err := environmentBlock(command.Env)
	if err != nil {
		return nil, err
	}

	flags := uint32(windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_SUSPENDED | windows.EXTENDED_STARTUPINFO_PRESENT)
	if command.Console {
		flags |= windows.CREATE_NEW_CONSOLE
	} else {
		flags |= windows.CREATE_NO_WINDOW
	}
	attributes, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, err
	}
	defer attributes.Delete()
	switch method {
	case methodBreakaway:
		flags |= windows.CREATE_BREAKAWAY_FROM_JOB
	case methodExplorer:
		parent, err := openExplorer()
		if err != nil {
			return nil, err
		}
		defer windows.CloseHandle(parent)
		if err := attributes.Update(windows.PROC_THREAD_ATTRIBUTE_PARENT_PROCESS,
			unsafe.Pointer(&parent), unsafe.Sizeof(parent)); err != nil {
			return nil, err
		}
	}

	startup := windows.StartupInfoEx{ProcThreadAttributeList: attributes.List()}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	var info windows.ProcessInformation
	if err := windows.CreateProcess(exe, line, nil, nil, false, flags, &env[0], dir,
		&startup.StartupInfo, &info); err != nil {
		return nil, &os.SyscallError{Syscall: "CreateProcess", Err: err}
	}
	defer windows.CloseHandle(info.Thread)
	started := &windowsProcess{id: info.ProcessId, handle: info.Process}

	// Suspended so far: a program that would end with this launcher never runs.
	// Jobs can be nested, so breaking away from one does not have to be enough.
	if method != methodExplorer {
		if still, err := inJob(info.Process); err != nil || still {
			started.kill()
			_ = windows.CloseHandle(info.Process)
			return nil, errors.New("it would end together with this launcher")
		}
	}
	if _, err := windows.ResumeThread(info.Thread); err != nil {
		started.kill()
		_ = windows.CloseHandle(info.Process)
		return nil, &os.SyscallError{Syscall: "ResumeThread", Err: err}
	}
	return started, nil
}

// openExplorer returns the desktop's Explorer. A program that gets it as its parent
// also gets its rights, so it must run as the same user and with the same rights as
// this launcher.
func openExplorer() (windows.Handle, error) {
	var id uint32
	if window := windows.GetShellWindow(); window != 0 {
		_, _ = windows.GetWindowThreadProcessId(window, &id)
	}
	if id == 0 {
		return 0, errors.New("Explorer is not running")
	}
	explorer, err := windows.OpenProcess(
		windows.PROCESS_CREATE_PROCESS|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, id)
	if err != nil {
		return 0, fmt.Errorf("cannot use Explorer: %w", err)
	}
	var token windows.Token
	if err := windows.OpenProcessToken(explorer, windows.TOKEN_QUERY, &token); err != nil {
		_ = windows.CloseHandle(explorer)
		return 0, fmt.Errorf("cannot read the rights of Explorer: %w", err)
	}
	defer token.Close()
	if err := sameRights(windows.GetCurrentProcessToken(), token); err != nil {
		_ = windows.CloseHandle(explorer)
		return 0, err
	}
	return explorer, nil
}

func sameRights(own, other windows.Token) error {
	if own.IsElevated() != other.IsElevated() {
		return errors.New("this launcher runs with other rights than Explorer, for example as administrator")
	}
	ownUser, err := own.GetTokenUser()
	if err != nil {
		return err
	}
	otherUser, err := other.GetTokenUser()
	if err != nil {
		return err
	}
	if !ownUser.User.Sid.Equals(otherUser.User.Sid) {
		return errors.New("this launcher runs as another user than Explorer")
	}
	return nil
}

// environmentBlock keeps the last value of a name, like os/exec does.
func environmentBlock(env []string) ([]uint16, error) {
	last := make(map[string]int, len(env))
	key := func(entry string) string {
		// Names like "=C:" start with the separator.
		if i := strings.IndexByte(entry[min(1, len(entry)):], '='); i >= 0 {
			return strings.ToUpper(entry[:i+1])
		}
		return strings.ToUpper(entry)
	}
	for i, entry := range env {
		last[key(entry)] = i
	}
	var block []uint16
	for i, entry := range env {
		if entry == "" || last[key(entry)] != i {
			continue
		}
		if strings.IndexByte(entry, 0) >= 0 {
			return nil, syscall.EINVAL
		}
		block = append(append(block, utf16.Encode([]rune(entry))...), 0)
	}
	if len(block) == 0 {
		block = append(block, 0)
	}
	return append(block, 0), nil
}
