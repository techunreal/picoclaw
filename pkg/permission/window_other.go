//go:build !windows

package permission

import "os/exec"

func hideWindow(*exec.Cmd) {}
