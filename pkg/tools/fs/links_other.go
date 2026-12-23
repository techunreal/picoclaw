//go:build !windows

package fstools

func isNameSurrogate(string) bool { return true }
