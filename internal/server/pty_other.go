//go:build !linux && !darwin && !windows

package server

import "os/exec"

func startPTY(_ *exec.Cmd, _, _ uint32) (ptySession, error) {
	return nil, errPTYUnsupported
}
