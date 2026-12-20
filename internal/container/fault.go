//go:build !buildlinkfault

package container

// The build link's faults are compiled in only with the build tag
// buildlinkfault (fault_on.go), for make build-link's case 4: a driver built
// without it, as every release and make build is, has no fault switch and
// these change nothing.

// faultFlush returns the build namespace's flush, unchanged.
func faultFlush(flush string) string { return flush }

// faultNetworkArgs adds nothing to the build network's creation.
func faultNetworkArgs() []string { return nil }

// faultCreateArgs returns the build container's creation arguments,
// unchanged.
func faultCreateArgs(args []string, _ string) []string { return args }

// faultBeforeRelayIsolation adds nothing to the relay's namespace.
func faultBeforeRelayIsolation(*build) error { return nil }

// faultBeforeCheck breaks nothing before the per-build check.
func faultBeforeCheck(*build) error { return nil }
