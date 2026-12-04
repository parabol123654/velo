//go:build unix

package agent

import (
	"os/exec"
	"syscall"
)

// killGroupOnCancel runs the command in its own process group and makes a
// timeout or interruption kill the whole group, so children such as git or
// node stop with the command.
func killGroupOnCancel(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
}

// killGroup kills what is left of the command's process group after the
// command itself has exited. While a child is alive the group exists, so its
// ID cannot have been reused; if none is, the kill finds nothing (ESRCH).
func killGroup(c *exec.Cmd) {
	if c.Process != nil {
		syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
	}
}
