// Package daemon owns the Phase 2 host process lifecycle and local state.
package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/auth"
	"github.com/mobiledevloperlab/nimote-connect/internal/buildinfo"
	"github.com/mobiledevloperlab/nimote-connect/internal/controlplane"
	"github.com/mobiledevloperlab/nimote-connect/internal/diagnostic"
	"github.com/mobiledevloperlab/nimote-connect/internal/privatefile"
	"github.com/mobiledevloperlab/nimote-connect/internal/tailcattransport"
	"github.com/mobiledevloperlab/nimote-connect/internal/thirdparty/tailcat"
	"tailscale.com/tailcfg"
)

const (
	stateDirectoryName  = "nimote-connect"
	lockFilename        = "daemon.pid"
	metadataFilename    = "tailcat-address"
	defaultDialTimeout  = time.Second
	defaultStopTimeout  = 5 * time.Second
	heartbeatInterval   = 30 * time.Second
	defaultRetryInitial = time.Second
	defaultRetryMaximum = 5 * time.Minute
)

var (
	// ErrAlreadyRunning is returned when the per-user daemon lock is held.
	ErrAlreadyRunning = diagnostic.New(
		"Nimote Connect is already running",
		"Another Nimote Connect daemon owns this user's local state.",
		"Use `nimoteconn status` to inspect it, or stop that daemon before starting another one.",
	)
	// ErrSSHUnavailable is intentionally stable and does not expose connection details.
	ErrSSHUnavailable = diagnostic.New(
		"SSH service is not reachable on localhost:22",
		"Nimote Connect only forwards to the local OpenSSH service on TCP port 22. The service is stopped, blocked, or configured to use another port.",
		"Enable and start OpenSSH, then confirm that it is listening on TCP port 22.",
		"If SSH uses a non-default port such as 2222, configure it to listen on port 22 before using this release.",
	)
)

// Transport is the minimal server surface the daemon owns.
type Transport interface {
	Address() string
	Close() error
}

// Reporter owns the control-plane lifecycle for one already-bound device.
// It never exposes the device credential or connection metadata in errors.
type Reporter interface {
	Register(context.Context, string) error
	Heartbeat(context.Context) error
	Offline(context.Context) error
}

// Config contains lifecycle dependencies. Call DefaultConfig for production.
type Config struct {
	PrivateOnly       bool // Keep the local lifecycle without opening a public transport.
	StateDir          string
	SSHAddress        string
	DialTimeout       time.Duration
	StopTimeout       time.Duration
	HeartbeatInterval time.Duration
	RetryInitial      time.Duration
	RetryMaximum      time.Duration
	NewTransport      func() (Transport, error)
	NewReporter       func() (Reporter, error)
	PID               int
}

// State is the externally visible daemon state. It never contains connection metadata.
type State struct {
	Running bool
	PID     int
}

// Service operates one user's Nimote Connect daemon state.
type Service struct {
	config Config
}

// DefaultConfig returns the production per-user configuration.
func DefaultConfig() (Config, error) {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return Config{}, diagnostic.New("could not locate the Nimote Connect configuration directory", "The operating system did not provide a usable per-user configuration directory.", "Run as the desktop user with a valid home directory, then retry.")
	}
	stateDir := filepath.Join(configDir, stateDirectoryName)
	enabled, _ := remoteMode(stateDir)
	return Config{
		StateDir:          stateDir,
		PrivateOnly:       !enabled,
		SSHAddress:        tailcattransport.SSHAddress,
		DialTimeout:       defaultDialTimeout,
		StopTimeout:       defaultStopTimeout,
		HeartbeatInterval: heartbeatInterval,
		RetryInitial:      defaultRetryInitial,
		RetryMaximum:      defaultRetryMaximum,
		NewTransport: func() (Transport, error) {
			if !enabled {
				return nil, errors.New("public transport is disabled; use nimote-host over existing SSH, or explicitly set NIMOTE_CONNECT_ENABLE_PUBLIC_TRANSPORT=1 for legacy transport")
			}
			return startAuthorizedTransport(stateDir)
		},
		NewReporter: defaultReporter(stateDir),
		PID:         os.Getpid(),
	}, nil
}

// New returns a lifecycle service after applying safe defaults.
func New(config Config) (*Service, error) {
	if config.StateDir == "" {
		return nil, errors.New("daemon state directory is required")
	}
	if config.SSHAddress == "" {
		config.SSHAddress = tailcattransport.SSHAddress
	}
	if config.DialTimeout <= 0 {
		config.DialTimeout = defaultDialTimeout
	}
	if config.StopTimeout <= 0 {
		config.StopTimeout = defaultStopTimeout
	}
	if config.HeartbeatInterval <= 0 {
		config.HeartbeatInterval = heartbeatInterval
	}
	if config.RetryInitial <= 0 {
		config.RetryInitial = defaultRetryInitial
	}
	if config.RetryMaximum < config.RetryInitial {
		config.RetryMaximum = defaultRetryMaximum
	}
	if config.NewTransport == nil {
		config.NewTransport = func() (Transport, error) {
			enabled, _ := remoteMode(config.StateDir)
			if !enabled {
				return nil, errors.New("public transport is disabled; use nimote-host over existing SSH")
			}
			return startAuthorizedTransport(config.StateDir)
		}
	}
	if config.PID <= 0 {
		config.PID = os.Getpid()
	}
	return &Service{config: config}, nil
}

// Start owns the local lifecycle and starts Tailcat only when explicitly enabled.
func (s *Service) Start(ctx context.Context, stdout io.Writer) (returnErr error) {
	if err := s.ensureStateDirectory(); err != nil {
		return err
	}
	lock, err := s.acquireDaemonLock()
	if err != nil {
		return err
	}
	defer func() {
		_ = unlock(lock)
		_ = lock.Close()
	}()
	ctx, stop, err := s.watchStop(ctx)
	if err != nil {
		return fmt.Errorf("prepare daemon shutdown: %w", err)
	}
	defer stop()
	_ = os.Remove(s.metadataPath())
	_ = os.Remove(s.remotePresencePath())
	if err := s.writePID(lock); err != nil {
		return err
	}
	if s.config.PrivateOnly {
		if _, err := auth.NewStore(s.config.StateDir).Load(); err != nil && !errors.Is(err, auth.ErrNoBinding) {
			return err
		}
		if _, err := fmt.Fprintln(stdout, "Nimote Connect is running with public transport disabled."); err != nil {
			return err
		}
		<-ctx.Done()
		return nil
	}
	s.reportRemotePresence(RemoteStarting)
	authorizationRequired := false
	defer func() {
		switch {
		case authorizationRequired:
			s.reportRemotePresence(RemoteAuthorizationRequired)
		case ctx.Err() != nil || returnErr == nil || errors.Is(returnErr, errPolicyChanged):
			_ = os.Remove(s.remotePresencePath())
		case errors.Is(returnErr, ErrSSHUnavailable):
			s.reportRemotePresence(RemoteSSHUnavailable)
		default:
			s.reportRemotePresence(RemoteServiceError)
		}
	}()
	if err := s.CheckSSH(ctx); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	var reporter Reporter
	if s.config.NewReporter != nil {
		reporter, err = s.config.NewReporter()
		if err != nil {
			authorizationRequired = errors.Is(err, controlplane.ErrAuthenticationRequired)
			return err
		}
	}

	transport, err := s.config.NewTransport()
	if errors.Is(err, controlplane.ErrAuthenticationRequired) {
		authorizationRequired = true
		_, writeErr := fmt.Fprintln(stdout, "Device authorization is invalid. Run nimoteconn login.")
		return writeErr
	}
	if err != nil {
		var details *diagnostic.Error
		if errors.As(err, &details) {
			return err
		}
		return diagnostic.Wrap(err, "could not start the secure Nimote tunnel", "The local tunnel could not be initialized after SSH passed its preflight check.", "Check the preceding SSH, host-key, binding, and control-plane diagnostics. If none were shown, retry with the current release and provide the timestamp to support.")
	}
	defer func() {
		if err := transport.Close(); returnErr == nil && err != nil {
			returnErr = fmt.Errorf("close Tailcat server: %w", err)
		}
	}()
	if err := s.writeTransportState(transport); err != nil {
		return err
	}
	defer os.Remove(s.metadataPath())
	defer os.Remove(filepath.Join(s.config.StateDir, "active-derp-map.json"))
	if reporter != nil {
		defer func() {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), s.config.StopTimeout)
			defer cancel()
			_ = reporter.Offline(shutdownCtx)
		}()
	}

	if _, err := fmt.Fprintln(stdout, "Nimote Connect is running. Press Ctrl+C to stop."); err != nil {
		return err
	}
	if reporter == nil {
		<-ctx.Done()
		return nil
	}
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	if secured, ok := transport.(interface{ Done() <-chan struct{} }); ok {
		go func() {
			select {
			case <-secured.Done():
				cancelRun()
			case <-runCtx.Done():
			}
		}()
	}
	err = s.maintainControlPlane(runCtx, reporter, transport)
	if ctx.Err() == nil && runCtx.Err() != nil && err == nil {
		if secured, ok := transport.(interface{ AuthorizationDenied() bool }); ok && secured.AuthorizationDenied() {
			err = controlplane.ErrAuthenticationRequired
		} else {
			return errPolicyChanged
		}
	}
	if errors.Is(err, controlplane.ErrAuthenticationRequired) {
		authorizationRequired = true
		// Exit successfully after closing the transport so launchd/systemd do
		// not restart a permanently revoked device in a failure loop.
		_, writeErr := fmt.Fprintln(stdout, "Device authorization was revoked or is invalid. Run nimoteconn login, then nimoteconn restart.")
		return writeErr
	}
	return err
}

// maintainControlPlane keeps one running transport registered. A temporary
// control-plane or network failure never tears down local SSH: registration is
// retried with a bounded exponential delay, and every successful retry publishes
// fresh metadata for the current Tailcat server.
func (s *Service) maintainControlPlane(ctx context.Context, reporter Reporter, transport Transport) error {
	heartbeats := time.NewTicker(s.config.HeartbeatInterval)
	defer heartbeats.Stop()

	retryDelay := s.config.RetryInitial
	retry := time.NewTimer(0)
	defer retry.Stop()
	registered := false
	everRegistered := false
	var lastCloudContact time.Time

	var publishCatalog func(context.Context, string, string) error
	var publicationUncertain bool
	var catalogServer *tailcattransport.Server
	var catalogs <-chan []tailcat.RelayNode
	var checks <-chan time.Time
	var ticker *time.Timer
	secured, ok := transport.(*authorizedTransport)
	if ok {
		ticker = time.NewTimer(2 * time.Second)
		defer ticker.Stop()
		checks = ticker.C
		catalogPublisher, canPublish := reporter.(interface {
			UpdateConnection(context.Context, string, string) error
		})
		srv, supportsCatalog := secured.server.(*tailcattransport.Server)
		if canPublish && supportsCatalog {
			catalogServer = srv
			catalogs = secured.catalog
			publishCatalog = catalogPublisher.UpdateConnection
		}
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case nodes := <-catalogs:
			if !registered {
				continue
			}
			node, metadata := catalogServer.RelayCatalogPublication(nodes, publicationUncertain)
			if metadata == "" {
				continue
			}
			if len(metadata) > tailcattransport.MaxRelayMetadataSize {
				continue
			}
			attempt, cancel := context.WithTimeout(ctx, s.config.StopTimeout)
			err := publishCatalog(attempt, node, metadata)
			publicationUncertain = err != nil
			cancel()
			if errors.Is(err, controlplane.ErrAuthenticationRequired) {
				return err
			}
			if err != nil {
				log.Printf("relay catalog publication: %v", err)
				continue
			}
			catalogServer.SetRelayNodes(nodes)
			if err := s.writeTransportState(transport); err != nil {
				return err
			}
		case <-checks:
			if !everRegistered {
				ticker.Reset(2 * time.Second)
				continue
			}
			changed, err := secured.refresh(ctx, func(ctx context.Context, metadata string) error {
				attempt, cancel := context.WithTimeout(ctx, s.config.StopTimeout)
				defer cancel()
				if err := reporter.Register(attempt, metadata); err != nil {
					return err
				}
				registered = true
				lastCloudContact = time.Now()
				s.reportRemotePresence(RemoteRegistered)
				retry.Stop()
				retryDelay = s.config.RetryInitial
				return nil
			})
			delay := 2 * time.Second
			if secured.selection.failures == 1 {
				delay = 150 * time.Millisecond
			}
			ticker.Reset(delay)
			if changed {
				if err := s.writeTransportState(transport); err != nil {
					return err
				}
			}
			if err != nil {
				if errors.Is(err, controlplane.ErrAuthenticationRequired) {
					return err
				}
				log.Printf("DERP switch: %v", err)
				if errors.Is(err, errRelayRegistration) {
					registered = false
					s.writeRemotePresence(RemoteRetrying, lastCloudContact)
					retry.Reset(0)
				}
			}
		case <-retry.C:
			attemptCtx, cancel := context.WithTimeout(ctx, s.config.StopTimeout)
			err := reporter.Register(attemptCtx, transport.Address())
			cancel()
			if errors.Is(err, controlplane.ErrAuthenticationRequired) {
				return err
			}
			if err == nil {
				registered = true
				everRegistered = true
				lastCloudContact = time.Now()
				s.reportRemotePresence(RemoteRegistered)
				retryDelay = s.config.RetryInitial
				continue
			}
			s.writeRemotePresence(RemoteRetrying, lastCloudContact)
			retry.Reset(retryDelay/2 + rand.N(max(time.Nanosecond, retryDelay/2)))
			retryDelay = nextRetryDelay(retryDelay, s.config.RetryMaximum)
		case <-heartbeats.C:
			if !registered {
				continue
			}
			heartbeatCtx, cancel := context.WithTimeout(ctx, s.config.StopTimeout)
			err := reporter.Heartbeat(heartbeatCtx)
			cancel()
			if errors.Is(err, controlplane.ErrAuthenticationRequired) {
				return err
			}
			if err == nil {
				lastCloudContact = time.Now()
				s.reportRemotePresence(RemoteRegistered)
				continue
			}
			registered = false
			s.writeRemotePresence(RemoteRetrying, lastCloudContact)
			retry.Reset(0)
		}
	}
}

func nextRetryDelay(current, maximum time.Duration) time.Duration {
	if current >= maximum/2 {
		return maximum
	}
	return current * 2
}

type controlPlaneReporter struct {
	revision   int64
	binding    auth.Binding
	client     *controlplane.Client
	descriptor controlplane.Descriptor
}

func defaultReporter(stateDir string) func() (Reporter, error) {
	return func() (Reporter, error) {
		binding, err := auth.NewStore(stateDir).Load()
		if err != nil {
			return nil, err
		}
		client, err := controlplane.New(binding.ControlPlaneURL)
		if err != nil {
			return nil, err
		}
		name, err := os.Hostname()
		if err != nil || strings.TrimSpace(name) == "" {
			name = "Nimote Connect device"
		}
		return &controlPlaneReporter{
			binding: binding,
			client:  client,
			descriptor: controlplane.Descriptor{
				Name: name, Platform: runtime.GOOS, Arch: runtime.GOARCH, ClientVersion: buildinfo.Version,
			},
		}, nil
	}
}

func (r *controlPlaneReporter) Register(ctx context.Context, metadata string) error {
	r.revision++
	return r.client.RegisterRevision(ctx, r.binding, r.descriptor, metadata, r.revision)
}

func (r *controlPlaneReporter) UpdateConnection(ctx context.Context, node, metadata string) error {
	r.revision++
	return r.client.UpdateConnection(ctx, r.binding, node, metadata, r.revision)
}

func (r *controlPlaneReporter) Heartbeat(ctx context.Context) error {
	return r.client.Heartbeat(ctx, r.binding)
}

func (r *controlPlaneReporter) Offline(ctx context.Context) error {
	return r.client.Offline(ctx, r.binding)
}

// Status reports whether another process currently owns the daemon lock.
func (s *Service) Status() (State, error) {
	file, err := os.OpenFile(s.lockPath(), os.O_RDWR, 0o600)
	if errors.Is(err, os.ErrNotExist) {
		return State{}, nil
	}
	if err != nil {
		return State{}, fmt.Errorf("open daemon state: %w", err)
	}
	defer file.Close()

	locked, err := tryLock(file)
	if err != nil {
		return State{}, fmt.Errorf("inspect daemon lock: %w", err)
	}
	if locked {
		_ = unlock(file)
		return State{}, nil
	}

	pid, err := readPID(file)
	if err != nil {
		return State{Running: true}, nil
	}
	alive, err := processAlive(pid)
	if err != nil {
		return State{}, fmt.Errorf("verify running daemon PID: %w", err)
	}
	if !alive {
		return State{Running: true}, nil
	}
	return State{Running: true, PID: pid}, nil
}

// Stop requests graceful shutdown and waits for the daemon lock to be released.
func (s *Service) Stop(ctx context.Context) (bool, error) {
	waitCtx, cancel := context.WithTimeout(ctx, s.config.StopTimeout)
	defer cancel()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()

	var state State
	var err error
	for {
		state, err = s.Status()
		if err != nil {
			return false, err
		}
		if !state.Running {
			return false, nil
		}
		if state.PID > 1 {
			break
		}
		select {
		case <-waitCtx.Done():
			return false, fmt.Errorf("timed out waiting for daemon startup: %w", waitCtx.Err())
		case <-ticker.C:
		}
	}

	if err := s.requestStop(waitCtx, state.PID); err != nil {
		return false, fmt.Errorf("stop running daemon: %w", err)
	}

	for {
		state, err = s.Status()
		if err != nil {
			return false, err
		}
		if !state.Running {
			return true, nil
		}
		select {
		case <-waitCtx.Done():
			return false, fmt.Errorf("timed out waiting for daemon to stop: %w", waitCtx.Err())
		case <-ticker.C:
		}
	}
}

// DebugAddress returns the ephemeral metadata only for the explicit debug command.
func (s *Service) DebugAddress() (string, error) {
	state, err := s.Status()
	if err != nil {
		return "", err
	}
	if !state.Running {
		return "", errors.New("Nimote Connect is not running")
	}
	if state.PID <= 1 {
		return "", errors.New("Tailcat metadata is not ready")
	}
	info, err := os.Lstat(s.metadataPath())
	if err != nil {
		return "", fmt.Errorf("read Tailcat metadata: %w", err)
	}
	if !privatefile.IsPrivate(s.metadataPath(), info) {
		return "", errors.New("Tailcat metadata file permissions are not private")
	}
	value, err := os.ReadFile(s.metadataPath())
	if err != nil {
		return "", fmt.Errorf("read Tailcat metadata: %w", err)
	}
	address := strings.TrimSpace(string(value))
	if address == "" {
		return "", errors.New("Tailcat metadata is not ready")
	}
	return address, nil
}

func (s *Service) ensureStateDirectory() error {
	if err := os.MkdirAll(s.config.StateDir, 0o700); err != nil {
		return fmt.Errorf("create daemon state directory: %w", err)
	}
	info, err := os.Lstat(s.config.StateDir)
	if err != nil {
		return fmt.Errorf("inspect daemon state directory: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("daemon state path must be a directory, not a symlink")
	}
	if err := privatefile.Secure(s.config.StateDir, 0o700); err != nil {
		return fmt.Errorf("secure daemon state directory: %w", err)
	}
	return nil
}

func (s *Service) acquireDaemonLock() (*os.File, error) {
	file, err := os.OpenFile(s.lockPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open daemon lock: %w", err)
	}
	if err := privatefile.Secure(s.lockPath(), 0o600); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("secure daemon lock: %w", err)
	}
	locked, err := tryLock(file)
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("acquire daemon lock: %w", err)
	}
	if !locked {
		_ = file.Close()
		return nil, ErrAlreadyRunning
	}
	if err := file.Truncate(0); err != nil {
		_ = unlock(file)
		_ = file.Close()
		return nil, fmt.Errorf("clear stale daemon PID: %w", err)
	}
	return file, nil
}

// CheckSSH checks whether the configured local SSH TCP listener accepts connections.
func (s *Service) CheckSSH(ctx context.Context) error {
	dialCtx, cancel := context.WithTimeout(ctx, s.config.DialTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(dialCtx, "tcp", s.config.SSHAddress)
	if err != nil {
		return ErrSSHUnavailable
	}
	_ = conn.Close()
	return nil
}

func (s *Service) writePID(file *os.File) error {
	if err := file.Truncate(0); err != nil {
		return fmt.Errorf("truncate daemon PID: %w", err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("seek daemon PID: %w", err)
	}
	if _, err := fmt.Fprintf(file, "%d\n", s.config.PID); err != nil {
		return fmt.Errorf("write daemon PID: %w", err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync daemon PID: %w", err)
	}
	return nil
}

func readPID(file *os.File) (int, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	value, err := io.ReadAll(io.LimitReader(file, 32))
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(value)))
	if err != nil || pid <= 1 {
		return 0, errors.New("invalid PID in daemon state")
	}
	return pid, nil
}

func (s *Service) writeTransportState(transport Transport) error {
	address := transport.Address()
	if err := s.writeMetadata(address); err != nil {
		return err
	}
	if secured, ok := transport.(*authorizedTransport); ok {
		state, err := json.Marshal(struct {
			Map            *tailcfg.DERPMap
			MetadataSHA256 string
		}{secured.selection.dm, fmt.Sprintf("%x", sha256.Sum256([]byte(address)))})
		if err != nil {
			return err
		}
		return s.writeStateFile(filepath.Join(s.config.StateDir, "active-derp-map.json"), string(state))
	}
	return nil
}

func (s *Service) writeMetadata(address string) error {
	if strings.TrimSpace(address) == "" {
		return errors.New("Tailcat returned empty connection metadata")
	}
	return s.writeStateFile(s.metadataPath(), address+"\n")
}

func (s *Service) writeStateFile(path, content string) error {
	temporary, err := os.CreateTemp(s.config.StateDir, ".nimote-state-*")
	if err != nil {
		return fmt.Errorf("create daemon state file: %w", err)
	}
	temporaryName := temporary.Name()
	defer os.Remove(temporaryName)
	if err := privatefile.Secure(temporaryName, 0o600); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("secure daemon state file: %w", err)
	}
	if _, err := io.WriteString(temporary, content); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("write daemon state file: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("sync daemon state file: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close daemon state file: %w", err)
	}
	if err := os.Rename(temporaryName, path); err != nil {
		return fmt.Errorf("publish daemon state file: %w", err)
	}
	return nil
}

func (s *Service) lockPath() string {
	return filepath.Join(s.config.StateDir, lockFilename)
}

func (s *Service) metadataPath() string {
	return filepath.Join(s.config.StateDir, metadataFilename)
}
