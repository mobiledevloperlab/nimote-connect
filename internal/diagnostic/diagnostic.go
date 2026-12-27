// Package diagnostic renders safe, actionable command-line failures.
package diagnostic

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
)

// Error contains user-safe context. It must never contain request URLs,
// addresses, credentials, proxy values, or server response bodies.
type Error struct {
	Title  string
	Detail string
	Help   []string
	cause  error
}

func New(title, detail string, help ...string) *Error {
	return &Error{Title: title, Detail: detail, Help: help}
}

// Wrap attaches a safe, actionable description to an internal error while
// retaining errors.Is/errors.As behavior for callers. Write never renders the
// wrapped error text.
func Wrap(cause error, title, detail string, help ...string) *Error {
	return &Error{Title: title, Detail: detail, Help: help, cause: cause}
}

func (e *Error) Error() string { return e.Title }
func (e *Error) Unwrap() error { return e.cause }

// Write follows the multi-line error/help convention used by modern CLIs.
func Write(writer io.Writer, err error) {
	var diagnosticError *Error
	if errors.As(err, &diagnosticError) {
		fmt.Fprintf(writer, "error: %s\n", diagnosticError.Title)
		if diagnosticError.Detail != "" {
			fmt.Fprintf(writer, "\n  %s\n", diagnosticError.Detail)
		}
		if len(diagnosticError.Help) > 0 {
			fmt.Fprintln(writer, "\nhelp:")
			for _, hint := range diagnosticError.Help {
				fmt.Fprintf(writer, "  - %s\n", hint)
			}
		}
		return
	}

	// Unknown wrapped errors may include credentials, addresses, request bodies,
	// or proxy configuration. Classify safe operating-system categories without
	// rendering their original text, so each command still tells the user which
	// local condition to correct.
	Write(writer, fallback(err))
}

func fallback(err error) *Error {
	switch {
	case errors.Is(err, context.Canceled):
		return New("Nimote Connect operation was cancelled", "The command was interrupted before it completed.", "Run the command again and keep the terminal open until it finishes.")
	case errors.Is(err, context.DeadlineExceeded):
		return New("Nimote Connect operation timed out", "The required local service or network operation did not finish before its deadline.", "Check local SSH, the user service manager, and network availability, then retry.")
	case errors.Is(err, os.ErrPermission), errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
		return New("local permission was denied", "Nimote Connect could not access required private state or service configuration.", "Run as the desktop user, check ownership of the Nimote Connect configuration directory, and do not use sudo for installation.")
	case errors.Is(err, os.ErrNotExist):
		return New("required local Nimote Connect state is missing", "A required executable, service definition, or local state file was not found.", "Run `nimoteconn install` to create the service, or log in again if the device binding is missing.")
	case errors.Is(err, syscall.ENOSPC):
		return New("local storage is full", "Nimote Connect could not save required local state.", "Free disk space, then run the command again.")
	case errors.Is(err, syscall.EROFS):
		return New("local filesystem is read-only", "Nimote Connect could not update its local state or service definition.", "Make the home filesystem writable, then retry as the desktop user.")
	default:
		return New("Nimote Connect could not complete a local operation", "The failure did not expose safe technical details, but it occurred before the command could complete.", "Check the command's service logs and the preceding diagnostic. If it persists, provide the command and timestamp to support.")
	}
}

// String is provided for tests and callers that need the exact CLI rendering.
func String(err error) string {
	var output strings.Builder
	Write(&output, err)
	return output.String()
}
