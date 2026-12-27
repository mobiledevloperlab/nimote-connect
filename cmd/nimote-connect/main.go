// Command nimote-connect is the Nimote Connect host-side CLI.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/mobiledevloperlab/nimote-connect/internal/cli"
	"github.com/mobiledevloperlab/nimote-connect/internal/diagnostic"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if os.Getenv("NIMOTE_CONNECT_DESKTOP_ERRORS") == "1" {
			fmt.Fprintln(os.Stderr, cli.DesktopErrorCode(err))
			os.Exit(1)
		}
		var hostExit *exec.ExitError
		if errors.As(err, &hostExit) && hostExit.ExitCode() > 0 {
			os.Exit(hostExit.ExitCode())
		}
		diagnostic.Write(os.Stderr, err)
		os.Exit(1)
	}
}
