//go:build windows

package cli

import (
	"os/exec"
	"syscall"
)

func startDesktop(path string, args ...string) error {
	command := exec.Command(path, args...)
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
	if err := command.Start(); err != nil {
		return err
	}
	// The desktop app outlives the CLI.
	return command.Process.Release()
}
