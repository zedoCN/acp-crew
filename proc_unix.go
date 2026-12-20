//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

func setupProcess(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func ownProcess(c *exec.Cmd) (func(), error) {
	pid := c.Process.Pid
	return func() { _ = syscall.Kill(-pid, syscall.SIGKILL) }, nil
}
