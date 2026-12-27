package hostservice

import (
	"os/exec"
	"syscall"
)

func hideManagerWindow(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}
