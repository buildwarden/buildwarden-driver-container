//go:build buildlinkfault

package container

import (
	"fmt"
	"os"
	"slices"
)

// faultEnv names the one part a driver built with the tag buildlinkfault
// breaks, for make build-link's case 4 (docs/guide.md, "The build link"):
// each fault breaks its part just before the per-build check, or where the
// part is made, as drift or a runtime default would.
const faultEnv = "WARDEN_BUILDLINK_FAULT"

// faults are the values faultEnv takes.
var faults = []string{"network-ipv6", "network-member", "build-namespace-rule",
	"build-namespace-ipv6", "resolver-rules", "relay-namespace-rule",
	"relay-namespace-hook-rule", "relay-namespace-ipv6", "net-raw", "host-mount"}

func fault() string {
	f := os.Getenv(faultEnv)
	if f != "" && !slices.Contains(faults, f) {
		fmt.Fprintf(os.Stderr, "%s=%q is not one of %v\n", faultEnv, f, faults)
		os.Exit(2)
	}
	return f
}

// faultFlush leaves the runtime's rules in the build namespace: docker's
// resolver redirection, and on another runtime a rule like it.
func faultFlush(flush string) string {
	if fault() != "resolver-rules" {
		return flush
	}
	return "iptables -t nat -A OUTPUT -d 127.0.0.11 -p udp --dport 53 " +
		"-j DNAT --to-destination 127.0.0.11:53\n"
}

// faultNetworkArgs gives the build network IPv6.
func faultNetworkArgs() []string {
	if fault() != "network-ipv6" {
		return nil
	}
	return []string{"--ipv6", "--subnet", "fd77:7761:7264::/64"}
}

// faultCreateArgs gives the build container NET_RAW, or mounts a host directory, in the build
// container. args ends with the image and its command, after which nothing
// is added; the options go after "create".
func faultCreateArgs(args []string, hostDir string) []string {
	var add []string
	switch fault() {
	case "net-raw":
		i := slices.Index(args, "--cap-drop")
		args = slices.Delete(slices.Clone(args), i, i+2)
		add = []string{"--cap-add", "NET_RAW"}
	case "host-mount":
		add = []string{"--volume", hostDir + ":/mnt/warden-fault"}
	default:
		return args
	}
	return slices.Insert(slices.Clone(args), 2, add...)
}

// faultBeforeRelayIsolation adds a rule to the relay's namespace before
// warden's, as an OCI hook, a CNI plugin or a runtime default would when the
// relay container starts: one that lets the relay reach everything.
func faultBeforeRelayIsolation(b *build) error {
	if fault() != "relay-namespace-hook-rule" {
		return nil
	}
	if _, err := b.sidecar("container:"+b.relayContainer,
		"iptables -A OUTPUT -j ACCEPT"); err != nil {
		return fmt.Errorf("%s=%s: %w", faultEnv, fault(), err)
	}
	return nil
}

// faultBeforeCheck breaks a part made per build just before the check: a
// stray member on the build network, a rule or IPv6 in either namespace.
func faultBeforeCheck(b *build) error {
	addRule := "iptables -A OUTPUT -d 1.1.1.1 -j ACCEPT"
	ipv6On := "[ -d /proc/sys/net/ipv6/conf ] || { echo 'this kernel has no IPv6' >&2; " +
		"exit 1; }\nfor f in /proc/sys/net/ipv6/conf/*/disable_ipv6; do echo 0 > $f; done"
	var err error
	switch fault() {
	case "network-member":
		name := "warden-stray-" + b.buildID
		b.strays = append(b.strays, name)
		_, err = runCLI("container", "run", "--detach", "--name", name,
			"--network", b.isolatedNetwork, b.holderImage)
	case "build-namespace-rule":
		_, err = b.sidecar("container:"+b.holderContainer, addRule)
	case "build-namespace-ipv6":
		_, err = b.sidecar("container:"+b.holderContainer, ipv6On)
	case "relay-namespace-rule":
		_, err = b.sidecar("container:"+b.relayContainer, addRule)
	case "relay-namespace-ipv6":
		_, err = b.sidecar("container:"+b.relayContainer, ipv6On)
	}
	if err != nil {
		return fmt.Errorf("%s=%s: %w", faultEnv, fault(), err)
	}
	return nil
}
