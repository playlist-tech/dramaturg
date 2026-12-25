//go:build !unix

package assess

import "os/exec"

func stopWithChildren(cmd *exec.Cmd) {}

func stopLeftovers(cmd *exec.Cmd) {}
