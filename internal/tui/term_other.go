//go:build !unix

package tui

import "os/exec"

func setCtty(*exec.Cmd) {}

// processAlive can't tell on this platform, so stale shell dirs are kept.
func processAlive(int) bool { return true }
