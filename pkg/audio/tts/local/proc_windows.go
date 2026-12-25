//go:build windows

package local

import (
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func isWindows() bool { return true }

var procGetShortPathNameW = syscall.NewLazyDLL("kernel32.dll").NewProc("GetShortPathNameW")

// shortPath returns the 8.3 form of path when the volume provides one. msiexec
// is most reliable when its package and TARGETDIR arguments contain no spaces.
func shortPath(path string) string {
	ptr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return path
	}
	buf := make([]uint16, 1024)
	n, _, _ := procGetShortPathNameW.Call(
		uintptr(unsafe.Pointer(ptr)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	if n == 0 || int(n) > len(buf) {
		return path
	}
	return syscall.UTF16ToString(buf[:n])
}

func hideWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= 0x08000000 // CREATE_NO_WINDOW
}

// processCommandLine returns the full command line of a running process.
func processCommandLine(pid int) (string, error) {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(process)
	return commandLine(process)
}

func commandLine(process windows.Handle) (string, error) {
	// The result is a UNICODE_STRING followed by its text. A command line has at
	// most 32767 characters, so this buffer always fits.
	buf := make([]uint64, (64*1024+64)/8)
	var size uint32
	if err := windows.NtQueryInformationProcess(
		process, windows.ProcessCommandLineInformation,
		unsafe.Pointer(&buf[0]), uint32(len(buf)*8), &size,
	); err != nil {
		return "", err
	}
	return (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0])).String(), nil
}

// killProcessTree ends a process and everything it started, but only if isOurs
// accepts its command line. The process stays open from the check to the end:
// Windows gives the ID of a finished process to another program, which must not
// be ended instead.
//
// It does not use taskkill, which can hang for a minute on a busy computer.
func killProcessTree(pid int, isOurs func(commandLine string) bool) bool {
	if pid <= 0 {
		return false
	}
	process, err := openForKill(uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(process)
	if line, err := commandLine(process); err != nil || !isOurs(line) {
		return false
	}
	killTree(process, uint32(pid))
	return true
}

func openForKill(pid uint32) (windows.Handle, error) {
	return windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
}

// killTree ends the parent first, so that it cannot start more children. Its ID
// is not given to another process while the handle is open.
func killTree(process windows.Handle, pid uint32) {
	started, err := startTime(process)
	_ = windows.TerminateProcess(process, 1)
	if err != nil {
		return
	}
	for _, childID := range childProcesses(pid) {
		child, err := openForKill(childID)
		if err != nil {
			continue
		}
		// Another program may have got the ID of the child in the meantime.
		if isChild(child, pid, started) {
			killTree(child, childID)
		}
		_ = windows.CloseHandle(child)
	}
}

// isChild reports whether the process was started by the one with this ID and
// start time. An older process only names an earlier owner of the ID.
func isChild(process windows.Handle, parentID uint32, parentStarted int64) bool {
	var info windows.PROCESS_BASIC_INFORMATION
	if err := windows.NtQueryInformationProcess(process, windows.ProcessBasicInformation,
		unsafe.Pointer(&info), uint32(unsafe.Sizeof(info)), nil); err != nil {
		return false
	}
	started, err := startTime(process)
	return err == nil && info.InheritedFromUniqueProcessId == uintptr(parentID) && started >= parentStarted
}

func startTime(process windows.Handle) (int64, error) {
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(process, &created, &exited, &kernel, &user); err != nil {
		return 0, err
	}
	return created.Nanoseconds(), nil
}

func childProcesses(pid uint32) []uint32 {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snapshot)
	var children []uint32
	entry := windows.ProcessEntry32{}
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if entry.ParentProcessID == pid && entry.ProcessID != pid {
			children = append(children, entry.ProcessID)
		}
	}
	return children
}
