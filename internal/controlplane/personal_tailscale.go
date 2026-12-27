package controlplane

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/mobiledevloperlab/nimote-connect/internal/auth"
	"github.com/mobiledevloperlab/nimote-connect/internal/personaltailscale"
)

// PersonalTailscale reads the optional connection on this device's binding.
// SetPersonalTailscale replaces it, with nil explicitly withdrawing it.
func (c *Client) PersonalTailscale(ctx context.Context, binding auth.Binding) (*personaltailscale.Config, error) {
	return c.personalTailscale(ctx, binding, map[string]any{"deviceId": binding.DeviceID})
}

func (c *Client) SetPersonalTailscale(ctx context.Context, binding auth.Binding, config *personaltailscale.Config) (*personaltailscale.Config, error) {
	if config != nil {
		if err := config.Validate(); err != nil {
			return nil, err
		}
	}
	return c.personalTailscale(ctx, binding, map[string]any{"deviceId": binding.DeviceID, "tailscale": config})
}

func (c *Client) personalTailscale(ctx context.Context, binding auth.Binding, payload any) (*personaltailscale.Config, error) {
	var response struct {
		Tailscale json.RawMessage `json:"tailscale"`
	}
	if err := c.post(ctx, "devices/personal-tailscale", payload, binding.DeviceCredential, &response); err != nil {
		return nil, err
	}
	var config *personaltailscale.Config
	if err := json.Unmarshal(response.Tailscale, &config); err != nil || (config != nil && config.Validate() != nil) {
		return nil, errors.New("invalid personal Tailscale response")
	}
	return config, nil
}
