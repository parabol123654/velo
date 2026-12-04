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
