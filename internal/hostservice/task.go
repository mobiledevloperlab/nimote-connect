package hostservice

import (
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"github.com/mobiledevloperlab/nimote-connect/internal/privatefile"
)

func taskIdentity() (string, string, error) {
	account, err := user.Current()
	if err != nil {
		return "", "", err
	}
	return "NimoteConnect-" + account.Uid, account.Uid, nil
}

func (s *Service) installWindows(ctx context.Context) error {
	task, sid, err := taskIdentity()
	if err != nil {
		return err
	}
	path := s.definitionPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := privatefile.Secure(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	previous, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if previous != nil {
		if err := VerifyWindowsTaskExecutable(path, s.config.Executable); err != nil {
			return err
		}
		if err := s.run(ctx, s.config.Executable, "stop"); err != nil {
			return fmt.Errorf("stop existing Nimote Connect: %w", err)
		}
	}
	document := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
<Triggers><LogonTrigger><Enabled>true</Enabled><UserId>%s</UserId></LogonTrigger></Triggers>
<Principals><Principal id="Author"><UserId>%s</UserId><LogonType>InteractiveToken</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal></Principals>
<Settings><MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy><DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries><StopIfGoingOnBatteries>false</StopIfGoingOnBatteries><ExecutionTimeLimit>PT0S</ExecutionTimeLimit><RestartOnFailure><Interval>PT1M</Interval><Count>3</Count></RestartOnFailure></Settings>
<Actions Context="Author"><Exec><Command>%s</Command><Arguments>start</Arguments></Exec></Actions></Task>`,
		xmlEscape(sid), xmlEscape(sid), xmlEscape(s.config.Executable))
	if err := writePrivateFile(path, taskXML(document)); err != nil {
		return err
	}
	if err := s.run(ctx, "schtasks.exe", "/Create", "/TN", task, "/XML", path, "/F"); err != nil {
		if previous != nil {
			return errors.Join(err, writePrivateFile(path, previous))
		}
		return errors.Join(err, os.Remove(path))
	}
	return s.run(ctx, "schtasks.exe", "/Run", "/TN", task)
}

func (s *Service) uninstallWindows(ctx context.Context, path string) error {
	if err := VerifyWindowsTaskExecutable(path, s.config.Executable); err != nil {
		return err
	}
	task, _, err := taskIdentity()
	if err != nil {
		return err
	}
	if err := s.run(ctx, s.config.Executable, "stop"); err != nil {
		return err
	}
	if err := s.run(ctx, "schtasks.exe", "/Delete", "/TN", task, "/F"); err != nil {
		return err
	}
	return os.Remove(path)
}

func (s *Service) restartWindows(ctx context.Context) error {
	if err := VerifyWindowsTaskExecutable(s.definitionPath(), s.config.Executable); err != nil {
		return err
	}
	task, _, err := taskIdentity()
	if err != nil {
		return err
	}
	if err := s.run(ctx, s.config.Executable, "stop"); err != nil {
		return err
	}
	return s.run(ctx, "schtasks.exe", "/Run", "/TN", task)
}

func taskXML(document string) []byte {
	units := utf16.Encode([]rune(document))
	raw := make([]byte, 2+2*len(units))
	binary.LittleEndian.PutUint16(raw, 0xfeff)
	for i, unit := range units {
		binary.LittleEndian.PutUint16(raw[2+i*2:], unit)
	}
	return raw
}

// VerifyWindowsTaskExecutable checks the persisted native task definition
// before an installer or service command acts on an existing registration.
func VerifyWindowsTaskExecutable(path, executable string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(raw) < 2 || len(raw)%2 != 0 || binary.LittleEndian.Uint16(raw) != 0xfeff {
		return errors.New("invalid Windows task definition")
	}
	units := make([]uint16, (len(raw)-2)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(raw[2+i*2:])
	}
	document := string(utf16.Decode(units))
	// The bytes are already decoded. Remove the UTF-16 declaration before XML parsing.
	if strings.HasPrefix(document, "<?xml") {
		_, document, _ = strings.Cut(document, "?>")
	}
	var definition struct {
		Commands []struct {
			Command   string
			Arguments string
		} `xml:"Actions>Exec"`
	}
	if err := xml.Unmarshal([]byte(document), &definition); err != nil {
		return err
	}
	if len(definition.Commands) != 1 || definition.Commands[0].Arguments != "start" ||
		!strings.EqualFold(filepath.Clean(definition.Commands[0].Command), filepath.Clean(executable)) {
		return errors.New("Windows task points outside the managed installation")
	}
	return nil
}
