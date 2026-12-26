// Package netbindtest is for tests that listen on every address of the computer.
//
// Windows adds two firewall rules for every program path that does so, and they stay
// after the program is gone. "go test" builds the test program in a new folder each
// time, so every run left new rules. Such a test starts with
//
//	if netbindtest.Rerun(t) {
//		return
//	}
//
// and then runs in a copy of the test program whose path never changes.
package netbindtest
