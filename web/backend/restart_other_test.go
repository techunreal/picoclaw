//go:build !windows

package main

import "os/exec"

func hideTestWindow(*exec.Cmd) {}
