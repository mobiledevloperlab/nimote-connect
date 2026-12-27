package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/mobiledevloperlab/nimote-connect/internal/diagnostic"
)

func launchGUI(ctx context.Context, args []string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	switch runtime.GOOS {
	case "darwin":
		app := filepath.Join(home, "Applications", "NimoteConn.app")
		openArgs := []string{"-a", app}
		if len(args) > 0 {
			openArgs = append(append(openArgs, "--args"), args...)
		}
		err = exec.CommandContext(ctx, "/usr/bin/open", openArgs...).Run()
	case "linux":
		err = startDesktop(filepath.Join(home, ".local", "share", "nimotehost", "nimoteconn-gui"), args...)
	case "windows":
		base := os.Getenv("LOCALAPPDATA")
		if !filepath.IsAbs(base) {
			return diagnostic.New("Could not locate the NimoteConn desktop app", "", "Run this command as the signed-in Windows user.")
		}
		err = startDesktop(filepath.Join(base, "NimoteHost", "nimoteconn-gui.exe"), args...)
	default:
		return diagnostic.New("NimoteConn desktop is unavailable on this system", "", "Use the supported desktop package for your operating system.")
	}
	if err != nil {
		return diagnostic.Wrap(err, "Could not open the NimoteConn desktop app", "", "Install a NimoteConn desktop bundle and run this command from your desktop session.")
	}
	return nil
}
