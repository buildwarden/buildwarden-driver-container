//go:build !guestfiles

package guestfiles

import (
	"errors"
	"testing"

	"github.com/buildwarden/buildwarden/driver"
)

// A build without the tag has no warden-io, and says so with the fix.
func TestStubRefuses(t *testing.T) {
	data, err := WardenIO()
	var fe *driver.FixableError
	if data != nil || !errors.As(err, &fe) || fe.Msg != Missing || fe.Fix != MissingFix {
		t.Errorf("WardenIO() = %d bytes, %#v", len(data), err)
	}
}
