// Package controlplane implements the daemon's narrow device-authenticated API.
package controlplane

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/auth"
	"github.com/mobiledevloperlab/nimote-connect/internal/diagnostic"
	"github.com/tailscale/tailcat"
)

const requestTimeout = 10 * time.Second

// ErrAuthenticationRequired distinguishes revoked credentials from transient
// network failures without exposing credentials in diagnostics.
var ErrAuthenticationRequired = errors.New("device authentication required")

// ErrRouteUnavailable indicates that the current deployment returned HTTP 404.
var ErrRouteUnavailable = errors.New("control-plane route unavailable")

// ErrUnavailable indicates an HTTPS failure that may succeed on a later attempt.
var ErrUnavailable = errors.New("control plane unavailable")

type authenticationError struct{ cause error }

func (e authenticationError) Error() string   { return e.cause.Error() }
func (e authenticationError) Unwrap() []error { return []error{ErrAuthenticationRequired, e.cause} }

type unavailableError struct{ cause error }

func (e unavailableError) Error() string   { return e.cause.Error() }
func (e unavailableError) Unwrap() []error { return []error{ErrUnavailable, e.cause} }

type Descriptor struct {
	Name          string `json:"name"`
	Platform      string `json:"platform"`
	Arch          string `json:"arch"`
	ClientVersion string `json:"clientVersion"`
}

type LoginStart struct {
	DeviceCode   string `json:"deviceCode"`
	UserCode     string `json:"userCode"`
	ExpiresIn    int    `json:"expiresIn"`
	PollInterval int    `json:"pollInterval"`
}

type LoginStatus struct {
	State            string `json:"state"`
	DeviceID         string `json:"deviceId"`
	DeviceCredential string `json:"deviceCredential"`
}

// Client does not log requests, bodies, credentials, or metadata.
type Client struct {
	baseURL string
	http    *http.Client
}

func New(baseURL string) (*Client, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if !strings.HasPrefix(baseURL, "https://") && !strings.HasPrefix(baseURL, "http://") {
		return nil, diagnostic.New(
			"Nimote Connect control plane is not configured",
			"This binary has no release control-plane configuration.",
			"Install the current Nimote Connect release.",
			"Set the control-plane URL only when developing or testing locally.",
		)
	}
	parsedURL, err := url.Parse(baseURL)
	if err != nil || parsedURL.Hostname() == "" {
		return nil, diagnostic.New(
			"Nimote Connect control plane configuration is invalid",
			"The release configuration does not contain a usable control-plane host name.",
			"Install the current Nimote Connect release.",
			"Set the control-plane URL only when developing or testing locally.",
		)
	}
	if parsedURL.User != nil || parsedURL.RawQuery != "" || parsedURL.Fragment != "" {
		return nil, diagnostic.New("control-plane configuration is unsafe", "The configured control-plane URL contains credentials, a query, or a fragment, which this client will not send.", "Install an unmodified release package, or use a plain HTTPS endpoint only for local development.")
	}
	if parsedURL.Scheme == "http" {
		ip := net.ParseIP(parsedURL.Hostname())
		if ip == nil || !ip.IsLoopback() {
			return nil, diagnostic.New("control-plane configuration requires HTTPS", "A non-loopback control-plane URL must use HTTPS.", "Install an unmodified release package, or use HTTPS for the control-plane endpoint.")
		}
	}
	client := newHTTPClient(parsedURL.Hostname())
	// Even same-origin redirects are unnecessary for this fixed API contract.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{baseURL: baseURL, http: client}, nil
}

func (c *Client) StartLogin(ctx context.Context, descriptor Descriptor) (LoginStart, error) {
	var response LoginStart
	err := c.post(ctx, "device-login/start", descriptor, "", &response)
	if err != nil {
		return LoginStart{}, err
	}
	if response.DeviceCode == "" || response.UserCode == "" || response.PollInterval <= 0 ||
		response.ExpiresIn <= 0 || response.ExpiresIn > 24*60*60 || response.PollInterval > 24*60*60 {
		return LoginStart{}, diagnostic.New(
			"received an incomplete device-login response",
			"The deployed control plane did not return all fields required to start approval.",
			"Update the client and confirm the current functions are deployed from the same release.",
		)
	}
	return response, nil
}

func (c *Client) LoginStatus(ctx context.Context, userCode, deviceCode string) (LoginStatus, error) {
	var response LoginStatus
	err := c.post(ctx, "device-login/status", map[string]string{"userCode": userCode, "deviceCode": deviceCode}, "", &response)
	if err != nil {
		return LoginStatus{}, err
	}
	return response, nil
}

func (c *Client) Register(ctx context.Context, binding auth.Binding, descriptor Descriptor, metadata string) error {
	return c.RegisterRevision(ctx, binding, descriptor, metadata, 1)
}
func (c *Client) RegisterRevision(ctx context.Context, binding auth.Binding, descriptor Descriptor, metadata string, revision int64) error {
	info, err := tailcat.ParseConnBlob(tailcat.ConnBlob(metadata))
	if err != nil {
		return diagnostic.New("local tunnel metadata is invalid", "Nimote Connect could not validate the newly created tunnel metadata.", "Restart Nimote Connect. If it persists, install the current release and contact support with the timestamp.")
	}
	body := map[string]any{
		"deviceId": binding.DeviceID, "descriptor": descriptor, "relayRevision": revision,
		"tailcatMetadata": metadata, "nodePublicKey": info.ServerPublic.String(),
	}
	if region := info.RegionID.Int64(); region > 0 && region <= 65535 {
		body["hostRelayRegion"] = region
	}
	return c.post(ctx, "devices/register", body, binding.DeviceCredential, nil)
}

func (c *Client) UpdateConnection(ctx context.Context, binding auth.Binding, node, metadata string, revision int64) error {
	return c.post(ctx, "devices/update-connection", map[string]any{"deviceId": binding.DeviceID, "nodePublicKey": node, "tailcatMetadata": metadata, "relayRevision": revision}, binding.DeviceCredential, nil)
}

func (c *Client) Heartbeat(ctx context.Context, binding auth.Binding) error {
	return c.post(ctx, "devices/heartbeat", map[string]string{"deviceId": binding.DeviceID}, binding.DeviceCredential, nil)
}

func (c *Client) Offline(ctx context.Context, binding auth.Binding) error {
	return c.post(ctx, "devices/offline", map[string]string{"deviceId": binding.DeviceID}, binding.DeviceCredential, nil)
}

func (c *Client) Revoke(ctx context.Context, binding auth.Binding) error {
	return c.post(ctx, "devices/revoke", map[string]string{"deviceId": binding.DeviceID}, binding.DeviceCredential, nil)
}

func (c *Client) post(ctx context.Context, path string, payload any, credential string, output any) error {
	contents, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode control plane request: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/"+path, bytes.NewReader(contents))
	if err != nil {
		return fmt.Errorf("create control plane request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	if credential != "" {
		request.Header.Set("X-Nimote-Device-Credential", credential)
	}
	response, err := c.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return unavailableError{classifyTransportError(err)}
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		err := classifyHTTPError(response.StatusCode)
		switch response.StatusCode {
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return unavailableError{err}
		default:
			return err
		}
	}
	if output == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 32*1024)).Decode(output); err != nil {
		return diagnostic.New(
			"received an invalid control-plane response",
			"The response could not be read as the expected Nimote Connect protocol.",
			"Update the client and confirm the deployed functions match the same release.",
		)
	}
	return nil
}

// classifyTransportError never includes the original transport error because it
// can contain hostnames, addresses, request details, or proxy configuration.
func classifyTransportError(err error) error {
	var dnsError *net.DNSError
	if errors.As(err, &dnsError) {
		return diagnostic.New(
			"could not resolve the Nimote Connect control plane",
			"The runtime resolver did not return an address. On managed Linux networks, a static binary can differ from the system resolver.",
			"Check the host DNS configuration and resolver policy.",
			"Allow outbound HTTPS (TCP/443) from this machine after DNS is available.",
		)
	}
	var certificateAuthorityError x509.UnknownAuthorityError
	var certificateHostnameError x509.HostnameError
	var certificateInvalidError x509.CertificateInvalidError
	if errors.As(err, &certificateAuthorityError) {
		return diagnostic.New(
			"could not establish a trusted control-plane certificate chain",
			"The TLS certificate was not trusted by this host before the device login request could be sent.",
			"Install the required organization CA in the system trust store if HTTPS inspection is used.",
			"Check the system clock and HTTPS proxy certificate configuration.",
		)
	}
	if errors.As(err, &certificateHostnameError) {
		return diagnostic.New(
			"control-plane certificate name did not match",
			"The TLS certificate presented by the network was not valid for the requested control-plane name.",
			"Check HTTPS inspection, proxy configuration, and DNS policy for this host.",
		)
	}
	if errors.As(err, &certificateInvalidError) {
		return diagnostic.New(
			"control-plane certificate is not currently valid",
			"The TLS certificate failed validity or permitted-use checks before device login.",
			"Check the machine clock and trusted CA/proxy certificate configuration.",
		)
	}
	var networkError net.Error
	if errors.As(err, &networkError) && networkError.Timeout() {
		return diagnostic.New(
			"timed out while reaching the Nimote Connect control plane",
			"The host did not complete its HTTPS connection before the request deadline.",
			"Allow outbound HTTPS (TCP/443) through the host firewall, gateway, or proxy.",
			"After connectivity is restored, run the command again.",
		)
	}
	return diagnostic.New(
		"could not reach the Nimote Connect control plane",
		"The HTTPS connection could not be established.",
		"Check outbound HTTPS (TCP/443), proxy settings, firewall policy, and network routing.",
		"Run the command again after the network path is available.",
	)
}

func classifyHTTPError(status int) error {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return authenticationError{cause: diagnostic.New(
			"Nimote Connect control plane denied the request",
			fmt.Sprintf("The service returned HTTP %d.", status),
			"Sign in again, then retry the operation.",
			"If it persists, ask the account administrator to verify the deployment.",
		)}
	case http.StatusNotFound:
		return diagnostic.Wrap(ErrRouteUnavailable,
			"Nimote Connect control-plane route was not found",
			"The deployed service does not expose the requested Nimote Connect operation.",
			"Update the client and confirm the current functions are deployed.",
		)
	case http.StatusTooManyRequests:
		return diagnostic.New(
			"Nimote Connect control plane is rate limiting requests",
			"The service temporarily rejected additional requests.",
			"Wait briefly before trying again.",
		)
	case http.StatusRequestTimeout, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return diagnostic.New(
			"Nimote Connect control plane is temporarily unavailable",
			fmt.Sprintf("The service returned HTTP %d.", status),
			"Wait briefly and try the command again.",
		)
	default:
		return diagnostic.New(
			"Nimote Connect control plane rejected the request",
			fmt.Sprintf("The service returned HTTP %d.", status),
			"Verify the client and deployed functions use the same release.",
		)
	}
}
