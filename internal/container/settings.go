package container

import (
	"strings"

	"github.com/buildwarden/buildwarden/driver"
	"github.com/buildwarden/buildwarden/driver/drivercmd"
)

// settings are the flags and keys of the driver name
// (specs/driver-contract/v1.md, Configuration): the relay image, with the
// variable that sets it; the common keys of the relay's release; and, for finch
// alone, whether a build starts its stopped VM, a key alone: a Bool flag in the
// kit can only turn a value on, and the override that matters is false, and the
// contract allows the driver no new variable (DRV-C9). The runtime is no
// setting: it is the driver's name.
func settings(name string) []drivercmd.Setting {
	runAndDoctor := []string{drivercmd.CmdRun, drivercmd.CmdDoctor}
	out := []drivercmd.Setting{
		{Name: "relay-image", Type: drivercmd.String,
			Key: "driver." + name + ".relay_image", Env: "WARDEN_RELAY_IMAGE",
			Commands: runAndDoctor,
			Usage: "image whose entry point is the relay, in place of a relay " +
				"from relay_source"},
		{Name: "relay-source", Type: drivercmd.String, Common: "relay_source",
			Commands: runAndDoctor,
			Usage: "where the relay's release comes from, a path or an https URL " +
				"(default " + defaultRelaySource + ")"},
		{Name: "relay-shapes", Type: drivercmd.StringList, Common: "relay_shapes",
			Commands: runAndDoctor,
			Usage: "what to take from the relay's release, in order (default [\"" +
				relayEntry + "\"], the one entry this driver runs)"},
		{Name: "relay-verify", Type: drivercmd.String, Common: "relay_verify",
			Commands: runAndDoctor,
			Usage: "what to check of the relay's release: none (default), " +
				"manifest or sha256:<hex>"},
	}
	if name == "finch" {
		out = append(out, drivercmd.Setting{Name: "start-vm", Type: drivercmd.Bool,
			Key: "driver.finch.start_vm", Commands: runAndDoctor,
			Usage: "start a stopped finch VM for a build (default true)"})
	}
	return out
}

// startFinchVM is whether a build starts finch's VM when it is stopped:
// [driver.finch] start_vm when set, used exclusively, else true (GLOBAL-10).
// where words its source for the messages: "the default", or "in <file>", the
// only level that sets it.
func startFinchVM(set driver.Settings) (start bool, where string) {
	v, ok := set.Bool("start-vm")
	if !ok {
		return true, "the default"
	}
	return v, "in " + fileOf(set.Source("start-vm"))
}

// fileOf is the file of a source the kit gives for a key read from one,
// "<file> [table] key".
func fileOf(source string) string {
	if i := strings.LastIndex(source, " ["); i >= 0 {
		return source[:i]
	}
	return source
}
