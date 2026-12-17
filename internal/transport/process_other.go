//go:build !windows

package transport

import "os/exec"

func hideProcess(c *exec.Cmd) {}
