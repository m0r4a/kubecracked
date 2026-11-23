//go:build unix

package tui

import (
	"os/exec"
	"syscall"
)

// setCtty makes the shell a session leader with the PTY as its controlling
// terminal, so job control and ctrl+c (SIGINT) work.
func setCtty(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
}
