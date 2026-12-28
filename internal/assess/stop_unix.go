//go:build unix

package assess

import (
	"os"
	"os/exec"
	"syscall"
)

const runnerReadFlags = os.O_RDONLY | syscall.O_NONBLOCK | syscall.O_NOCTTY

func stopWithChildren(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

func stopLeftovers(cmd *exec.Cmd) {
	if cmd.Process != nil {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
