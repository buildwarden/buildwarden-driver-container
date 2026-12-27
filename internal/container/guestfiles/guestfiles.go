// Package guestfiles holds the file the driver puts into its build
// containers: warden-io for Linux, for the architecture the driver is built
// for. make assets writes it into this directory, untracked, and make build
// embeds it in the driver (build tag guestfiles). Nothing else in the driver
// finds it: no other place is looked in and it is never built at run time.
package guestfiles

import "github.com/buildwarden/buildwarden/driver"

// What a driver built without its guest files says, in a build's refusal and
// in doctor's.
const (
	Missing    = "this warden-driver-container was built without its guest files"
	MissingFix = "build it with 'make build' in buildwarden-driver-container, which " +
		"embeds them"
)

// WardenIO returns warden-io, built from the kit pin, or a fixable error from
// a driver built without it.
func WardenIO() ([]byte, error) {
	if len(wardenIO) == 0 {
		return nil, driver.Fixable(MissingFix, "%s", Missing)
	}
	return wardenIO, nil
}
