// Package tailscalewizard implements the desktop GUI's per-user CLI commands.
package tailscalewizard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/auth"
	"github.com/mobiledevloperlab/nimote-connect/internal/controlplane"
	"github.com/mobiledevloperlab/nimote-connect/internal/diagnostic"
	"github.com/mobiledevloperlab/nimote-connect/internal/personaltailscale"
)

type bindingConfig struct {
	State     string                    `json:"state"`
	DeviceID  string                    `json:"deviceId,omitempty"`
	Tailscale *personaltailscale.Config `json:"tailscale,omitempty"`
}

func Run(ctx context.Context, name string, args []string, stdout io.Writer) error {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help")) {
		_, err := fmt.Fprintf(stdout, `Usage: %s <command>

Commands:
  detect [SSH_PORT [TAILSCALE_IP]]           Detect a local Tailscale address and SSH listener
  status                                    Show the saved route for this computer
  enable DEVICE_ID TAILSCALE_IP SSH_PORT DNS Publish the route (pass "" if MagicDNS is off)
  disable DEVICE_ID                         Remove the saved route

Command results are returned as JSON.
`, name)
		return err
	}
	action := args[0]
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	encoder := json.NewEncoder(stdout)
	switch {
	case action == "detect" && len(args) <= 3,
		action == "status" && len(args) == 1,
		action == "disable" && len(args) == 2,
		action == "enable" && len(args) == 5:
	default:
		return diagnostic.New("Invalid personal Tailscale command or arguments", "",
			fmt.Sprintf("Run `%s help` to see the supported commands and arguments.", name))
	}
	var portIndex, port int
	if action == "detect" && len(args) > 1 {
		portIndex = 1
	}
	if action == "enable" {
		portIndex = 3
	}
	if portIndex > 0 {
		var err error
		port, err = strconv.Atoi(args[portIndex])
		if err != nil || port < 1 || port > 65535 {
			return diagnostic.New("Invalid SSH port", "", "Enter a port number from 1 to 65535.")
		}
	}
	if action == "detect" {
		ip := ""
		if len(args) == 3 {
			ip = args[2]
		}
		return encoder.Encode(personaltailscale.Detect(ctx, port, ip))
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	binding, err := auth.NewStore(filepath.Join(dir, "nimote-connect")).Load()
	if err != nil {
		return encoder.Encode(bindingConfig{State: "unbound"})
	}
	if action != "status" && args[1] != binding.DeviceID {
		return diagnostic.New("The device ID does not match this computer's binding", "",
			fmt.Sprintf("Run `%s status` and use the current deviceId.", name))
	}
	client, err := controlplane.New(binding.ControlPlaneURL)
	if err != nil {
		return err
	}
	var config *personaltailscale.Config
	switch action {
	case "status":
		config, err = client.PersonalTailscale(ctx, binding)
	case "disable":
		config, err = client.SetPersonalTailscale(ctx, binding, nil)
		if err == nil && config != nil {
			return diagnostic.New("Could not confirm removal of the personal Tailscale route", "",
				fmt.Sprintf("Run `%s status` and retry if the route is still present.", name))
		}
	case "enable":
		value := personaltailscale.Config{IP: args[2], Port: port, MagicDNS: args[4]}
		if err := personaltailscale.Verify(ctx, value); err != nil {
			return diagnostic.Wrap(err, "Could not verify the local Tailscale route", "",
				fmt.Sprintf("Run `%s detect` to check the Tailscale address, MagicDNS name, and SSH listener.", name))
		}
		config, err = client.SetPersonalTailscale(ctx, binding, &value)
		if err == nil && (config == nil || *config != value) {
			return diagnostic.New("Could not confirm the personal Tailscale route was saved", "",
				fmt.Sprintf("Run `%s status` and retry if the route is missing.", name))
		}
	}
	if errors.Is(err, controlplane.ErrAuthenticationRequired) {
		return encoder.Encode(bindingConfig{State: "unbound"})
	}
	if action == "status" && errors.Is(err, controlplane.ErrRouteUnavailable) {
		return encoder.Encode(bindingConfig{State: "unavailable"})
	}
	if err != nil {
		return err
	}
	return encoder.Encode(bindingConfig{State: "bound", DeviceID: binding.DeviceID, Tailscale: config})
}
