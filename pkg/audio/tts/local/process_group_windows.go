package local

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32           = windows.NewLazySystemDLL("kernel32.dll")
	procIsProcessInJob = kernel32.NewProc("IsProcessInJob")
	procOpenJobObjectW = kernel32.NewProc("OpenJobObjectW")
)

const (
	jobObjectQuery     = 0x0004
	jobObjectTerminate = 0x0008
)

// processGroup is a named job object that every PicoClaw process using a voice
// keeps open. Windows ends the processes in it when the last of them closes it
// or ends, however that happens.
//
// Every start of a voice gets a new job. One that was used before cannot always
// be used again: Windows ties it to the job that PicoClaw itself runs in, and
// refuses processes from another one with "Access is denied".
type processGroup struct {
	id  string
	mu  sync.Mutex
	job windows.Handle
}

func newProcessGroup(root, name string) (*processGroup, error) {
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(random)
	jobName, err := windows.UTF16PtrFromString(jobObjectName(root, name, id))
	if err != nil {
		return nil, err
	}
	// Without security attributes no child process inherits the handle.
	job, err := windows.CreateJobObject(nil, jobName)
	if err != nil {
		return nil, fmt.Errorf("could not create the job object: %w", err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("could not set up the job object: %w", err)
	}
	return &processGroup{id: id, job: job}, nil
}

// joinProcessGroup opens the group of a running voice. It returns nil if there is
// none, because the voice ended or an older version started it.
func joinProcessGroup(root, name, id string) (*processGroup, error) {
	if id == "" {
		return nil, nil
	}
	jobName, err := windows.UTF16PtrFromString(jobObjectName(root, name, id))
	if err != nil {
		return nil, err
	}
	const access = jobObjectQuery | jobObjectTerminate
	job, _, err := procOpenJobObjectW.Call(access, 0, uintptr(unsafe.Pointer(jobName))) // not inherited
	if job == 0 {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return nil, nil
		}
		return nil, fmt.Errorf("could not open the job object: %w", err)
	}
	return &processGroup{id: id, job: windows.Handle(job)}, nil
}

// jobObjectName is the same for every process that uses the same data folder,
// and different for every other folder.
func jobObjectName(root, name, id string) string {
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	sum := sha256.Sum256([]byte(strings.ToLower(root) + "\x00" + name))
	return `Local\picoclaw-tts-` + hex.EncodeToString(sum[:16]) + "-" + id
}

// start runs cmd as a member of the group. The process does not run before it is
// a member, so its own children are members too.
func (g *processGroup) start(cmd *exec.Cmd) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.job == 0 {
		return errors.New("PicoClaw is shutting down")
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := uint32(cmd.Process.Pid)
	err := g.add(pid)
	if err == nil {
		err = resumeProcess(pid)
	}
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("could not start the process in its job object: %w", err)
	}
	return nil
}

func (g *processGroup) add(pid uint32) error {
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer windows.CloseHandle(process)
	if err := windows.AssignProcessToJobObject(g.job, process); err != nil {
		return fmt.Errorf("assign: %w", err)
	}
	return nil
}

// resumeProcess lets a process run that was created suspended.
func resumeProcess(pid uint32) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ThreadEntry32{}
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if err != nil {
			return fmt.Errorf("open thread: %w", err)
		}
		defer windows.CloseHandle(thread)
		if _, err = windows.ResumeThread(thread); err != nil {
			return fmt.Errorf("resume: %w", err)
		}
		return nil
	}
	return err
}

// contains reports whether the process belongs to the group.
func (g *processGroup) contains(pid int) bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.job == 0 || pid <= 0 {
		return false
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(process)
	var member int32
	ok, _, _ := procIsProcessInJob.Call(uintptr(process), uintptr(g.job), uintptr(unsafe.Pointer(&member)))
	return ok != 0 && member != 0
}

// running reports whether any process of the group is left.
func (g *processGroup) running() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.job == 0 {
		return false
	}
	// JOBOBJECT_BASIC_ACCOUNTING_INFORMATION
	var info struct {
		times  [4]int64
		counts [4]uint32 // page faults, total, active and terminated processes
	}
	err := windows.QueryInformationJobObject(g.job, windows.JobObjectBasicAccountingInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil)
	return err == nil && info.counts[2] > 0
}

// terminate ends every process of the group.
func (g *processGroup) terminate() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.job != 0 {
		_ = windows.TerminateJobObject(g.job, 1)
	}
}

// close stops using the group. Windows itself ends the processes with the last
// user, so onLast is not needed here.
func (g *processGroup) close(_ func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.job != 0 {
		_ = windows.CloseHandle(g.job)
		g.job = 0
	}
}

func lockFile(file *os.File, shared bool) error {
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if !shared {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	err := windows.LockFileEx(windows.Handle(file.Fd()), flags, 0, 1, 0, &windows.Overlapped{})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return errLocked
	}
	return err
}

func unlockFile(file *os.File) {
	_ = windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &windows.Overlapped{})
}
