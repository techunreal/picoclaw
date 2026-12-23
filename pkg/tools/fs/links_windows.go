package fstools

import "golang.org/x/sys/windows"

// isNameSurrogate reports whether a reparse point stands for another file or
// folder, like junctions and all kinds of links do.
func isNameSurrogate(path string) bool {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return true
	}
	var data windows.Win32finddata
	handle, err := windows.FindFirstFile(name, &data)
	if err != nil {
		return true
	}
	_ = windows.FindClose(handle)
	return data.Reserved0&0x20000000 != 0
}
