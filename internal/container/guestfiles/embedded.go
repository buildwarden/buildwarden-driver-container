//go:build guestfiles

package guestfiles

import _ "embed"

// wardenIO is what make assets wrote here. With the tag and the file absent,
// the build stops.
//
//go:embed warden-io-linux
var wardenIO []byte
