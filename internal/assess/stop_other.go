//go:build !unix

package assess

import (
	"os"
	"os/exec"
)

const runnerReadFlags = os.O_RDONLY

func stopWithChildren(cmd *exec.Cmd) {}

func stopLeftovers(cmd *exec.Cmd) {}
