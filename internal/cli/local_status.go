package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/auth"
	"github.com/mobiledevloperlab/nimote-connect/internal/buildinfo"
	"github.com/mobiledevloperlab/nimote-connect/internal/daemon"
	"github.com/mobiledevloperlab/nimote-connect/internal/diagnostic"
)

type localStatus struct {
	Version         string                   `json:"version"`
	Bound           bool                     `json:"bound"`
	Binding         string                   `json:"binding"`
	Running         bool                     `json:"running"`
	Daemon          string                   `json:"daemon"`
	RemoteAccess    daemon.RemoteAccessState `json:"remoteAccess"`
	SSHTCP          string                   `json:"sshTcp,omitempty"`
	DeviceName      string                   `json:"deviceName,omitempty"`
	ApprovalDetails bool                     `json:"approvalDetails,omitempty"`
	Host            string                   `json:"host,omitempty"`
	Platform        string                   `json:"platform,omitempty"`
	CheckedAt       *time.Time               `json:"checkedAt,omitempty"`
}

func writeLocalStatus(ctx context.Context, output io.Writer, stateDir string, service *daemon.Service, diagnostics bool) error {
	state, err := service.Status()
	if err != nil && !diagnostics {
		return err
	}
	_, bindingErr := auth.NewStore(stateDir).Load()
	report := localStatus{
		Version: buildinfo.Version, Bound: bindingErr == nil, Binding: "bound",
		Running: state.Running, Daemon: "stopped", RemoteAccess: service.RemoteAccess(state),
	}
	switch {
	case errors.Is(bindingErr, auth.ErrNoBinding):
		report.Binding = "missing"
	case bindingErr != nil:
		report.Binding = "unreadable"
	}
	if err != nil {
		report.Daemon = "unknown"
	} else if state.Running {
		report.Daemon = "starting"
		if state.PID > 1 {
			report.Daemon = "running"
		}
	}
	if diagnostics {
		now := time.Now().UTC()
		report.CheckedAt = &now
		report.Platform = runtime.GOOS + "/" + runtime.GOARCH
		report.SSHTCP = "reachable"
		if err := service.CheckSSH(ctx); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			report.SSHTCP = "unreachable"
		}
		report.Host = localHostStatus(ctx)
		if err := ctx.Err(); err != nil {
			return err
		}
	} else {
		report.DeviceName, _ = os.Hostname()
		report.ApprovalDetails = true
	}
	return json.NewEncoder(output).Encode(report)
}

func localHostStatus(ctx context.Context) string {
	executable, _, err := hostExecutable()
	if err != nil {
		return "unknown"
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, executable, "deploy", "status").Output()
	if errors.Is(err, os.ErrNotExist) {
		return "missing"
	}
	var result struct {
		Installed *bool `json:"installed"`
		Running   *bool `json:"running"`
	}
	if err != nil || json.Unmarshal(output, &result) != nil {
		return "unknown"
	}
	switch {
	case result.Installed != nil && !*result.Installed:
		return "missing"
	case result.Running == nil:
		return "unknown"
	case *result.Running:
		return "running"
	default:
		return "stopped"
	}
}

// waitForReady requires three consecutive observations of the same daemon PID.
// A process that exits and is relaunched between checks cannot pass the gate.
func waitForReady(ctx context.Context, output io.Writer, status func() (daemon.State, error), interval time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var pid, stable int
	for {
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return diagnostic.Wrap(err, "Nimote Connect did not reach stable local startup",
					"The daemon did not keep the same running process through three checks.",
					"Check the user service logs and run `nimoteconn doctor` to inspect local prerequisites.")
			}
			return err
		}
		state, err := status()
		if err != nil {
			return err
		}
		switch {
		case !state.Running || state.PID <= 1:
			pid, stable = 0, 0
		case state.PID != pid:
			pid, stable = state.PID, 1
		default:
			stable++
		}
		if stable == 3 {
			_, err := fmt.Fprintln(output, "Nimote Connect daemon is stable.")
			return err
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}
