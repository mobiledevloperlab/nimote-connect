package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/hostservice"
	"github.com/mobiledevloperlab/nimotehost/pkg/hostclient"
)

// The bundled Host owns installation and performs the final idle shutdown.
// This probe uses its read APIs before Connect changes the service or binding.
func checkConnectUpgrade(ctx context.Context, out io.Writer) error {
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	var status struct {
		Schema            int                       `json:"schema"`
		OK                bool                      `json:"ok"`
		Binary            string                    `json:"binary"`
		Version           string                    `json:"version"`
		Installed         *bool                     `json:"installed"`
		ServiceRegistered *bool                     `json:"service_registered"`
		Running           *bool                     `json:"running"`
		Error             *struct{ Message string } `json:"error"`
	}
	data, cmdErr := exec.CommandContext(ctx, binary, "deploy", "status").Output()
	if err := json.Unmarshal(data, &status); err != nil || status.Schema != 1 {
		return errors.New("Could not read the existing NimoteHost installation status")
	}
	if cmdErr != nil || !status.OK {
		if status.Error != nil {
			// Older state names are migrated by Host setup, which also checks the
			// legacy service before touching it. Keep that migration available.
			if strings.HasPrefix(status.Error.Message, "legacy Host state is present;") {
				fmt.Fprintln(out, "Legacy NimoteHost found. The Host setup step will check and migrate it.")
				return nil
			}
			return fmt.Errorf("Could not check NimoteHost: %s", status.Error.Message)
		}
		return errors.New("Could not check the existing NimoteHost installation")
	}
	if status.Installed == nil || status.ServiceRegistered == nil || status.Running == nil {
		return errors.New("Incomplete NimoteHost installation status")
	}
	if *status.ServiceRegistered {
		if !*status.Installed {
			return errors.New("The existing NimoteHost service has no managed installation. Repair the service before upgrading")
		}
		if err := checkManagedService(status.Binary); err != nil {
			return err
		}
	}
	if *status.Running {
		if !*status.ServiceRegistered {
			return errors.New("A foreground NimoteHost is running. Let its tasks finish and stop it before upgrading")
		}
		client := hostclient.Client{Transport: hostclient.CommandTransport(binary, "rpc-stream")}
		if err := checkHostWork(ctx, &client); err != nil {
			return err
		}
	}
	if *status.Installed && !strings.Contains(status.Version, "+connect.") {
		fmt.Fprintf(out, "Upgrading NimoteHost %s to Nimote Connect. Host data and the existing SSH command are retained.\n", status.Version)
	}
	return nil
}

func checkManagedService(binary string) error {
	if runtime.GOOS == "windows" {
		config, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		return hostservice.VerifyWindowsTaskExecutable(filepath.Join(config, "nimotehost", "service.xml"), binary)
	}
	var definition, executable string
	if runtime.GOOS == "darwin" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		definition = filepath.Join(home, "Library", "LaunchAgents", "com.nimotehost.plist")
		var escaped bytes.Buffer
		if err := xml.EscapeText(&escaped, []byte(binary)); err != nil {
			return err
		}
		executable = "<string>" + escaped.String() + "</string>"
	} else {
		config, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		definition = filepath.Join(config, "systemd", "user", "nimotehost.service")
		quoted := strings.NewReplacer("%", "%%", "\\", "\\\\", `"`, `\"`).Replace(binary)
		executable = `ExecStart="` + quoted + `" start`
	}
	data, err := os.ReadFile(definition)
	if err != nil {
		return fmt.Errorf("Read the existing NimoteHost service: %w", err)
	}
	matched := bytes.Contains(data, []byte(executable))
	if runtime.GOOS == "linux" {
		matched = false
		for line := range strings.SplitSeq(string(data), "\n") {
			if line == executable {
				matched = true
				break
			}
		}
	}
	if !matched {
		return errors.New("The existing NimoteHost service points outside the managed installation. Review its service configuration before upgrading")
	}
	return nil
}

func checkHostWork(ctx context.Context, client *hostclient.Client) error {
	caps, err := client.Capabilities(ctx)
	if err != nil {
		return fmt.Errorf("Check existing NimoteHost capabilities: %w", err)
	}
	if !caps.Supports("idle_shutdown") {
		return errors.New("This older NimoteHost needs to be stopped before upgrading. Let its tasks finish first")
	}
	var sessions []struct {
		State    string
		Finished *time.Time
	}
	if err := client.Do(ctx, "GET", "/v1/sessions", nil, &sessions); err != nil {
		return fmt.Errorf("Check existing NimoteHost sessions: %w", err)
	}
	for _, session := range sessions {
		if session.State == "running" || session.State == "canceled" && session.Finished == nil {
			return errors.New("NimoteHost has active tasks. Let them finish before running the installer again")
		}
	}
	if !caps.Supports("github_issue_tasks_v1") {
		return nil
	}
	seen := map[string]bool{}
	for path := "/v1/github-tasks"; ; {
		var page struct {
			Tasks []struct{ Running bool }
			Next  string `json:"next_cursor"`
		}
		if err := client.Do(ctx, "GET", path, nil, &page); err != nil {
			return fmt.Errorf("Check existing NimoteHost workflows: %w", err)
		}
		for _, task := range page.Tasks {
			if task.Running {
				return errors.New("NimoteHost has active GitHub workflows. Let them finish before upgrading")
			}
		}
		if page.Next == "" {
			return nil
		}
		if seen[page.Next] {
			return errors.New("NimoteHost returned a repeated workflow cursor")
		}
		seen[page.Next] = true
		path = "/v1/github-tasks?cursor=" + url.QueryEscape(page.Next)
	}
}
