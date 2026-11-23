//go:build !unix

package tui

import "os/exec"

func setCtty(*exec.Cmd) {}
