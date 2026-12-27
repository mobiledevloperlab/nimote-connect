//go:build !windows

package hostservice

import "os/exec"

func hideManagerWindow(*exec.Cmd) {}
