package diagnostic

import (
	"context"
	"errors"
	"testing"
)

func TestStringUsesActionableMultiLineFormat(t *testing.T) {
	err := New("could not reach the control plane", "The HTTPS connection timed out.", "Allow outbound HTTPS (TCP/443).", "Run the command again.")
	got := String(err)
	want := "error: could not reach the control plane\n\n  The HTTPS connection timed out.\n\nhelp:\n  - Allow outbound HTTPS (TCP/443).\n  - Run the command again.\n"
	if got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}

func TestStringHidesUnknownErrorDetails(t *testing.T) {
	got := String(errors.New("dial private-host.example: secret"))
	if got == "" || contains(got, "private-host") || contains(got, "secret") {
		t.Fatalf("String() leaked unknown error details: %q", got)
	}
	if !contains(got, "could not complete a local operation") || !contains(got, "service logs") {
		t.Fatalf("String() did not provide safe next steps: %q", got)
	}
}

func TestStringClassifiesCancellationWithoutLeakingDetails(t *testing.T) {
	got := String(context.DeadlineExceeded)
	if !contains(got, "operation timed out") || !contains(got, "local SSH") {
		t.Fatalf("String() did not classify deadline: %q", got)
	}
}

func contains(value, fragment string) bool {
	for index := 0; index+len(fragment) <= len(value); index++ {
		if value[index:index+len(fragment)] == fragment {
			return true
		}
	}
	return false
}
