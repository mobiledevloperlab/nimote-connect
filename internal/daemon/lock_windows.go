package daemon

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/mobiledevloperlab/nimote-connect/internal/privatefile"
	"golang.org/x/sys/windows"
)

// Windows byte-range locks are mandatory. Reserve a byte well beyond the PID
// record so another process can still read the PID while this lock is held.
func tryLock(file *os.File) (bool, error) {
	region := windows.Overlapped{OffsetHigh: 1}
	err := windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &region)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	return err == nil, err
}

func unlock(file *os.File) error {
	region := windows.Overlapped{OffsetHigh: 1}
	return windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &region)
}

func processAlive(pid int) (bool, error) {
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return false, nil
	}
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(process)
	state, err := windows.WaitForSingleObject(process, 0)
	return state == uint32(windows.WAIT_TIMEOUT), err
}

func (s *Service) stopEventName(pid int) (*uint16, error) {
	path, err := filepath.Abs(s.config.StateDir)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(strings.ToLower(path)))
	return windows.UTF16PtrFromString(fmt.Sprintf(`Global\NimoteConnect-%x-%d`, digest[:16], pid))
}

func (s *Service) watchStop(ctx context.Context) (context.Context, func(), error) {
	name, err := s.stopEventName(s.config.PID)
	if err != nil {
		return ctx, nil, err
	}
	descriptor, err := privatefile.OwnerEventSecurityDescriptor()
	if err != nil {
		return ctx, nil, err
	}
	attrs := windows.SecurityAttributes{SecurityDescriptor: descriptor}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	event, err := windows.CreateEvent(&attrs, 1, 0, name)
	if err != nil {
		if event != 0 {
			_ = windows.CloseHandle(event)
		}
		return ctx, nil, err
	}
	watch, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer windows.CloseHandle(event)
		for watch.Err() == nil {
			result, err := windows.WaitForSingleObject(event, 100)
			if err != nil || result != uint32(windows.WAIT_TIMEOUT) {
				cancel()
				return
			}
		}
	}()
	return watch, func() {
		cancel()
		<-done
	}, nil
}

func (s *Service) requestStop(ctx context.Context, pid int) error {
	name, err := s.stopEventName(pid)
	if err != nil {
		return err
	}
	event, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, name)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return err
	}
	defer windows.CloseHandle(event)
	if pid == os.Getpid() {
		return windows.SetEvent(event)
	}
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return nil
	}
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	if err := windows.SetEvent(event); err != nil {
		return err
	}
	for ctx.Err() == nil {
		state, err := windows.WaitForSingleObject(process, 25)
		if err != nil || state != uint32(windows.WAIT_TIMEOUT) {
			return err
		}
	}
	return ctx.Err()
}
