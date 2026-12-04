//go:build !unix

package agent

import "os/exec"

// killGroupOnCancel does nothing here: a timeout kills only the command.
func killGroupOnCancel(*exec.Cmd) {}

// killGroup does nothing here.
func killGroup(*exec.Cmd) {}
