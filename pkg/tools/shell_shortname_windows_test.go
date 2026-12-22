package tools

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// shortName returns the 8.3 form of an existing path, for example
// C:\Users\RUNNER~1\AppData. GitHub's Windows runners use it in TEMP.
func shortName(t *testing.T, path string) string {
	t.Helper()
	long, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetShortPathName(long, &buf[0], uint32(len(buf)))
	if err != nil {
		t.Fatalf("GetShortPathName(%q): %v", path, err)
	}
	short := windows.UTF16ToString(buf[:n])
	if filepath.Base(short) == filepath.Base(path) {
		t.Skip("this drive does not create short names")
	}
	return short
}

func TestShellTool_ShortNameWorkspace(t *testing.T) {
	parent, workspace := guardWorkspace(t)
	checkGuardThroughAlias(t, parent, workspace, shortName(t, workspace))
}
