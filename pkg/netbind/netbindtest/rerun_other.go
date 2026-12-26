//go:build !windows

package netbindtest

import "testing"

// Rerun does nothing here: only Windows adds firewall rules for each program path.
func Rerun(t *testing.T) (done bool) {
	t.Helper()
	return false
}
