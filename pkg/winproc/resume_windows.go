//go:build windows

// Package winproc has helpers for starting processes on Windows.
package winproc

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Resume lets a process run that was created with CREATE_SUSPENDED.
func Resume(pid uint32) error {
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
