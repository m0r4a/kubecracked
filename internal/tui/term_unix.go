//go:build unix

package tui

import (
	"errors"
	"os/exec"
	"syscall"
)

// setCtty makes the shell a session leader with the PTY as its controlling
// terminal, so job control and ctrl+c (SIGINT) work.
func setCtty(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
}

// processAlive reports whether a process with this pid exists.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
