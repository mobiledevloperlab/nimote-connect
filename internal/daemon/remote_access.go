package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/auth"
)

const (
	remotePreferenceFile = "remote-access"
	remotePresenceFile   = "remote-presence"
	remotePresenceTTL    = 90 * time.Second
)

// RemoteAccessState separates the saved preference from cloud registration.
type RemoteAccessState struct {
	Enabled          bool              `json:"enabled"`
	Online           bool              `json:"online"`
	Phase            RemoteAccessPhase `json:"phase,omitempty"`
	LastCloudContact *time.Time        `json:"lastCloudContact,omitempty"`
}

// RemoteAccessPhase describes the current registration or the last startup failure.
type RemoteAccessPhase string

const (
	RemoteStarting              RemoteAccessPhase = "starting"
	RemoteRegistered            RemoteAccessPhase = "online"
	RemoteRetrying              RemoteAccessPhase = "retrying"
	RemoteSSHUnavailable        RemoteAccessPhase = "ssh_unreachable"
	RemoteAuthorizationRequired RemoteAccessPhase = "authorization_required"
	RemoteServiceError          RemoteAccessPhase = "service_error"
)

func remoteMode(dir string) (enabled, explicitlySet bool) {
	value, err := os.ReadFile(filepath.Join(dir, remotePreferenceFile))
	if errors.Is(err, os.ErrNotExist) {
		return os.Getenv("NIMOTE_CONNECT_ENABLE_PUBLIC_TRANSPORT") == "1", false
	}
	return err == nil && strings.TrimSpace(string(value)) == "enabled", true
}

// RemoteAccess reports registration for the currently running daemon. A marker
// from a stopped daemon or an expired cloud heartbeat cannot report online.
func (s *Service) RemoteAccess(state State) RemoteAccessState {
	enabled, explicitlySet := remoteMode(s.config.StateDir)
	presence := s.remotePresencePath()
	file, err := os.Open(presence)
	if err != nil {
		return RemoteAccessState{Enabled: enabled}
	}
	defer file.Close()
	value, readErr := io.ReadAll(io.LimitReader(file, 128))
	fields := strings.Fields(string(value))
	info, statErr := file.Stat()
	if readErr != nil || statErr != nil || len(fields) < 2 || len(fields) > 3 {
		return RemoteAccessState{Enabled: enabled}
	}
	current := state.Running && state.PID > 1 && fields[0] == strconv.Itoa(state.PID)
	phase := RemoteAccessPhase(fields[1])
	switch phase {
	case RemoteStarting, RemoteRegistered, RemoteRetrying:
		if !current {
			return RemoteAccessState{Enabled: enabled}
		}
	case RemoteSSHUnavailable, RemoteAuthorizationRequired, RemoteServiceError:
		if state.Running && !current {
			return RemoteAccessState{Enabled: enabled}
		}
		// The last failure belongs to the previous binding after a new login.
		if binding, err := os.Stat(filepath.Join(s.config.StateDir, "device-binding.json")); err != nil || binding.ModTime().After(info.ModTime()) {
			return RemoteAccessState{Enabled: enabled}
		}
	default:
		return RemoteAccessState{Enabled: enabled}
	}
	if !explicitlySet {
		enabled = true
	}
	if !enabled {
		return RemoteAccessState{}
	}
	result := RemoteAccessState{Enabled: true, Phase: phase}
	if phase == RemoteRegistered {
		lastContact := info.ModTime().UTC()
		result.LastCloudContact = &lastContact
		age := time.Since(lastContact)
		result.Online = age >= 0 && age < remotePresenceTTL
		if !result.Online {
			result.Phase = RemoteRetrying
		}
	} else if phase == RemoteRetrying && len(fields) == 3 {
		if timestamp, err := strconv.ParseInt(fields[2], 10, 64); err == nil && timestamp > 0 {
			lastContact := time.Unix(timestamp, 0).UTC()
			result.LastCloudContact = &lastContact
		}
	}
	return result
}

// SetRemoteAccess saves the user's choice and asks the service manager to apply
// it. Serializing this transaction keeps concurrent desktop and CLI actions
// from restoring another action's preference.
func (s *Service) SetRemoteAccess(ctx context.Context, enabled bool, restart func(context.Context) error) error {
	if err := s.ensureStateDirectory(); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(s.config.StateDir, "remote-access.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	acquired, err := tryLock(lock)
	if err != nil {
		return err
	}
	if !acquired {
		return errors.New("another remote access change is running; try again")
	}
	defer unlock(lock)

	if enabled {
		if _, err := auth.NewStore(s.config.StateDir).Load(); err != nil {
			return err
		}
		if err := s.CheckSSH(ctx); err != nil {
			return err
		}
	}
	path := filepath.Join(s.config.StateDir, remotePreferenceFile)
	previous, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	choice := "disabled\n"
	if enabled {
		choice = "enabled\n"
	}
	state, err := s.Status()
	if err != nil {
		return err
	}
	if string(previous) == choice {
		if state.Running && (!enabled || s.RemoteAccess(state).Online) {
			return nil
		}
	}
	if err := s.writeStateFile(path, choice); err != nil {
		return fmt.Errorf("save remote access preference: %w", err)
	}
	if err := restart(ctx); err != nil {
		var restoreErr error
		if previous == nil {
			restoreErr = os.Remove(path)
		} else {
			restoreErr = s.writeStateFile(path, string(previous))
		}
		if restoreErr != nil {
			return errors.Join(err, fmt.Errorf("restore remote access preference: %w", restoreErr))
		}
		if state.Running {
			current, statusErr := s.Status()
			if statusErr == nil && !current.Running {
				if recoverErr := restart(context.WithoutCancel(ctx)); recoverErr != nil {
					return errors.Join(err, fmt.Errorf("restore background service: %w", recoverErr))
				}
			}
		}
		return err
	}
	return nil
}

func (s *Service) remotePresencePath() string {
	return filepath.Join(s.config.StateDir, remotePresenceFile)
}

func (s *Service) reportRemotePresence(status RemoteAccessPhase) {
	s.writeRemotePresence(status, time.Time{})
}

func (s *Service) writeRemotePresence(status RemoteAccessPhase, lastContact time.Time) {
	// This local indicator is advisory. Registration must continue if another
	// process prevents a status update or the home directory becomes read-only.
	record := fmt.Sprintf("%d %s", s.config.PID, status)
	if !lastContact.IsZero() {
		record += " " + strconv.FormatInt(lastContact.Unix(), 10)
	}
	_ = s.writeStateFile(s.remotePresencePath(), record+"\n")
}
