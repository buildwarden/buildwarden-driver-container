package container

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/lesiw/ctrctl"
)

// The build link's parts (docs/guide.md, "The build link"): what DRV-79
// rests on in every configuration, by these names in the guide, the errors
// and doctor.
const (
	partEngine    = "engine"
	partNetwork   = "build network"
	partBuildNS   = "build namespace"
	partContainer = "build container"
	partRelayNS   = "relay namespace"
)

// madePerBuild are the parts each build makes and checks before its build
// container starts, in the order the check takes them after the engine.
var madePerBuild = []string{partNetwork, partBuildNS, partContainer, partRelayNS}

// guestTCPPorts are the relay's guest ports the build may open on TCP; UDP
// 53 is the other. The claim port (8301) and every other port are not.
const guestTCPPorts = "53,80,443,8300"

// ipv6Off disables IPv6 on every interface of the namespace and drops every
// IPv6 packet, in both cases before anything of the build runs there. A
// kernel without IPv6 has no /proc/sys/net/ipv6, and nothing to disable.
const ipv6Off = `if [ -d /proc/sys/net/ipv6/conf ]; then
  for f in /proc/sys/net/ipv6/conf/*/disable_ipv6; do echo 1 > "$f"; done
fi
ip6tables -P INPUT DROP
ip6tables -P FORWARD DROP
ip6tables -P OUTPUT DROP
`

// flushRules removes every rule the runtime put in the namespace, in both
// netfilter backends: docker's DNS redirection to 127.0.0.11 is in one or the
// other, depending on the host.
const flushRules = `for t in raw mangle nat filter; do
  iptables-legacy -t $t -F 2>/dev/null || true
  iptables-legacy -t $t -X 2>/dev/null || true
  ip6tables-legacy -t $t -F 2>/dev/null || true
  ip6tables-legacy -t $t -X 2>/dev/null || true
done
nft flush ruleset
`

// buildRules makes the relay the build namespace's only network path: the
// build's DNS and web traffic, to any address, goes to the relay; it may
// open the relay's guest ports and its own loopback, not docker's resolver;
// nothing reaches it that it did not open. %[1]s is the relay's address.
const buildRules = `iptables -t nat -A OUTPUT -p udp --dport 53 -j DNAT --to-destination %[1]s:53
iptables -t nat -A OUTPUT -p tcp --dport 53 -j DNAT --to-destination %[1]s:53
iptables -t nat -A OUTPUT -p tcp --dport 80 -j DNAT --to-destination %[1]s:80
iptables -t nat -A OUTPUT -p tcp --dport 443 -j DNAT --to-destination %[1]s:443
iptables -A OUTPUT -o lo -d 127.0.0.11 -j DROP
iptables -A OUTPUT -o lo -j ACCEPT
iptables -A OUTPUT -d %[1]s -p udp --dport 53 -j ACCEPT
iptables -A OUTPUT -d %[1]s -p tcp -m multiport --dports ` + guestTCPPorts + ` -j ACCEPT
iptables -A OUTPUT -m conntrack --ctstate ESTABLISHED -j ACCEPT
iptables -P OUTPUT DROP
iptables -A INPUT -i lo -j ACCEPT
iptables -A INPUT -m conntrack --ctstate ESTABLISHED -j ACCEPT
iptables -P INPUT DROP
iptables -P FORWARD DROP
`

// buildNamespaceScript is what the sidecar runs in the holder's namespace,
// before the build container exists (BOOT-01). The build container never
// holds CAP_NET_ADMIN or CAP_NET_RAW.
func buildNamespaceScript(relayIP string) string {
	return "set -e\n" + faultFlush(flushRules) + ipv6Off + fmt.Sprintf(buildRules, relayIP)
}

// relayRefused are the addresses the relay's namespace may not open a
// connection to: what GUEST-46 refuses a host-mode relay (loopback,
// unspecified, RFC 1918, link-local unicast and multicast, the metadata
// addresses), and every build's block, whose gateways are the host's and
// whose other addresses are other builds'. IPv6 is dropped whole.
var relayRefused = []string{"0.0.0.0/8", "10.0.0.0/8", "127.0.0.0/8",
	"169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16", "224.0.0.0/24",
	"100.100.100.200/32", "100.64.87.0/24"}

// relayNamespaceScript bounds the relay's egress (GUEST-46 makes it the
// driver's in container mode), in the relay container's namespace, before
// relay-started: loopback, replies and its own resolvers on port 53 are
// accepted; new connections to relayRefused are rejected, so the relay
// answers such a request at once (502), as a host-mode relay does; the
// rest, the internet, is the relay's. The runtime's resolver rules there
// (docker's redirection of 127.0.0.11) are kept: the relay resolves through
// them. It prints the namespace's dump before its rules, relayApplied, a
// line for each resolver it opened (relayResolverLine), which the relay's
// claim names, and the dump after its rules; from the two dumps
// relayReference makes what the check compares with.
func relayNamespaceScript() string {
	return "set -e\n" + dumpScript + "echo '" + relayApplied + "'\n" + ipv6Off +
		`iptables -A OUTPUT -o lo -j ACCEPT
iptables -A OUTPUT -m conntrack --ctstate ESTABLISHED -j ACCEPT
for ns in $(awk '$1 == "nameserver" && $2 !~ /:/ { print $2 }' /etc/resolv.conf); do
  iptables -A OUTPUT -d "$ns" -p udp --dport 53 -j ACCEPT
  iptables -A OUTPUT -d "$ns" -p tcp --dport 53 -j ACCEPT
  echo "` + relayResolverLine + `$ns"
done
for n in ` + strings.Join(relayRefused, " ") + `; do
  iptables -A OUTPUT -d "$n" -j REJECT
done
` + dumpScript
}

// dumpScript prints a namespace's rules in both backends and its IPv6 state,
// each under a header line of its own: what the check reads. Counters are
// left out (nft -s) or removed (canonical).
const dumpScript = `echo '## iptables-legacy'; iptables-legacy-save 2>/dev/null || true
echo '## ip6tables-legacy'; ip6tables-legacy-save 2>/dev/null || true
echo '## nft'; nft -s list ruleset 2>/dev/null
echo '## ipv6'
if [ -d /proc/sys/net/ipv6/conf ]; then
  for f in /proc/sys/net/ipv6/conf/*/disable_ipv6; do echo "$f $(cat "$f")"; done
fi
`

// relayApplied is the line relayNamespaceScript prints after the relay
// namespace's dump before its rules; the resolvers and the dump after them
// follow.
const relayApplied = "==== warden applied its rules"

// namespaceDump is a namespace as dumpScript reads it: its rules, a line
// each, and the interfaces whose IPv6 is not disabled.
type namespaceDump struct {
	rules []string
	ipv6  []string
}

// parseDump reads dumpScript's output. Comment lines of the save tools
// (their dates) and chains' counters are dropped, so that two dumps of one
// ruleset are equal.
func parseDump(out string) namespaceDump {
	var d namespaceDump
	d.ipv6 = scanDump(out, func(section, _, line string) {
		d.rules = append(d.rules, section+": "+line)
	})
	return d
}

// scanDump calls rule for each line of dumpScript's output that parseDump
// keeps, with its section, the table it is in ("nat" in iptables-save's
// form, "ip nat" in nft's) and the line, and returns the interfaces whose
// IPv6 is not disabled.
func scanDump(out string, rule func(section, table, line string)) (ipv6 []string) {
	section, table, depth := "", "", 0
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "## "):
			section, table, depth = strings.TrimPrefix(line, "## "), "", 0
			continue
		case section == "ipv6":
			if f := strings.Fields(line); len(f) == 2 && f[1] != "1" {
				iface := strings.TrimPrefix(f[0], "/proc/sys/net/ipv6/conf/")
				ipv6 = append(ipv6, strings.TrimSuffix(iface, "/disable_ipv6"))
			}
			continue
		case strings.HasPrefix(line, "#"):
			continue
		}
		if i := strings.LastIndex(line, " ["); i >= 0 && strings.HasSuffix(line, "]") {
			line = line[:i]
		}
		table = tableOf(line, table, depth)
		rule(section, table, line)
		if section == "nft" {
			depth += strings.Count(line, "{") - strings.Count(line, "}")
			if depth <= 0 {
				table, depth = "", 0
			}
		}
	}
	return ipv6
}

// tableOf is the table a dump's line opens, iptables-save's *<table> or, at
// nft's top level (depth 0), table <family> <name> {; else table, the one it
// is in.
func tableOf(line, table string, depth int) string {
	switch {
	case strings.HasPrefix(line, "*"):
		return strings.TrimPrefix(line, "*")
	case depth == 0 && strings.HasPrefix(line, "table ") && strings.HasSuffix(line, " {"):
		return strings.TrimSuffix(strings.TrimPrefix(line, "table "), " {")
	}
	return table
}

// relayReference is what the relay's namespace must hold from now on, as
// the sidecar printed it before its rules (before) and after them (after):
// the dump after, less each rule the namespace held before that is not the
// runtime's resolver. A rule an OCI hook, a CNI plugin or a runtime default
// put there before isolation is then one warden did not add, which the
// check refuses, as it does one added later.
func relayReference(before, after string) namespaceDump {
	var foreign []string
	scanDump(before, func(section, table, line string) {
		if !structuralLine(line) && !resolverRule(table, line) {
			foreign = append(foreign, section+": "+line)
		}
	})
	want := parseDump(after)
	want.rules = slices.DeleteFunc(want.rules, func(r string) bool {
		return slices.Contains(foreign, r)
	})
	return want
}

// structuralLine reports whether a dump's line is its frame, which matches
// no packet: a table, a chain and its policy, or the end of either, in
// iptables-save's form or nft's.
func structuralLine(line string) bool {
	switch {
	case line == "COMMIT", line == "}":
		return true
	case strings.HasPrefix(line, "*"), strings.HasPrefix(line, ":"):
		return true
	case strings.HasPrefix(line, "table "), strings.HasPrefix(line, "chain "):
		return strings.HasSuffix(line, " {")
	case strings.HasPrefix(line, "type "):
		return strings.Contains(line, " hook ") && strings.HasSuffix(line, ";")
	}
	return false
}

// resolverRule reports whether a line of the table is the runtime's
// resolver: docker's nat rules that send the relay's queries to 127.0.0.11
// to its embedded DNS server and back. They match that address alone, on
// the relay's own loopback.
func resolverRule(table, line string) bool {
	if table != "nat" && table != "ip nat" {
		return false
	}
	if strings.HasPrefix(line, "ip daddr 127.0.0.11 ") ||
		strings.HasPrefix(line, "ip saddr 127.0.0.11 ") {
		return true
	}
	f := strings.Fields(line)
	return len(f) > 4 && f[0] == "-A" && (f[2] == "-d" || f[2] == "-s") &&
		f[3] == "127.0.0.11/32"
}

// compareDump is what is unsound in got, a namespace that should hold
// exactly want's rules with IPv6 off on every interface; "" when nothing is.
func compareDump(ns string, got, want namespaceDump) string {
	if len(got.ipv6) > 0 {
		return fmt.Sprintf("%s has IPv6 enabled (%s)", ns, strings.Join(got.ipv6, ", "))
	}
	for _, r := range got.rules {
		if !slices.Contains(want.rules, r) {
			return fmt.Sprintf("%s has a rule warden did not add: %s", ns, r)
		}
	}
	for _, r := range want.rules {
		if !slices.Contains(got.rules, r) {
			return fmt.Sprintf("%s lacks a rule warden added: %s", ns, r)
		}
	}
	return ""
}

// namespaceFix is the fix for a namespace whose rules or IPv6 are not as
// warden made them.
const namespaceFix = "stop what adds rules to containers' namespaces; warden doctor " +
	"checks the runtime"

// sidecar runs script in the trusted sidecar image, --privileged, in the
// network namespace netns (container:<name>, or none for a namespace of its
// own), and returns its standard output; its standard error goes to the
// driver's.
func (b *build) sidecar(netns, script string) (string, error) {
	args := append(slices.Clone(ctrctl.Cli), "container", "run", "--rm",
		"--network", netns, "--privileged", b.netnsImage, script)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	return string(out), err
}

// checkBuildLink is the per-build check (DRV-82): after the build container
// is created and before it starts, each part made per build is read and
// compared with what warden made, in madePerBuild's order. The first part
// found unsound refuses the build with a fixable error naming it. The engine
// was checked before anything was created (checkEngineLink).
func (b *build) checkBuildLink() error {
	if err := faultBeforeCheck(b); err != nil {
		return err
	}
	if err := b.checkNetwork(); err != nil {
		return err
	}
	ref, err := b.sidecar("none", "set -e\n"+flushRules+ipv6Off+
		fmt.Sprintf(buildRules, b.subnet.RelayIP)+dumpScript)
	if err != nil {
		return fmt.Errorf("build link: reading warden's rules in a namespace of their "+
			"own: %w", err)
	}
	if err := b.checkNamespace(partBuildNS, "container:"+b.holderContainer,
		"the build's namespace", parseDump(ref)); err != nil {
		return err
	}
	if err := b.checkContainer(); err != nil {
		return err
	}
	return b.checkNamespace(partRelayNS, "container:"+b.relayContainer,
		"the relay's namespace", b.relayWant)
}

// checkNamespace reads the namespace netns and refuses the build when it is
// not want, with IPv6 off.
func (b *build) checkNamespace(part, netns, what string, want namespaceDump) error {
	out, err := b.sidecar(netns, dumpScript)
	if err != nil {
		return fmt.Errorf("build link: reading %s: %w", what, err)
	}
	if bad := compareDump(what, parseDump(out), want); bad != "" {
		return linkError(part, namespaceFix, "%s", bad)
	}
	return nil
}

// networkInspect is the part of a network inspect the check reads, from
// docker's, podman's and finch's JSON alike: encoding/json matches the
// field names without regard to case, and podman's own names are tagged.
type networkInspection struct {
	Driver      string
	EnableIPv6  bool
	IPv6Enabled bool `json:"ipv6_enabled"`
	IPAM        struct{ Config []struct{ Subnet string } }
	Subnets     []struct{ Subnet string }
}

// checkNetwork refuses the build when its network is not a bridge with
// exactly the build's /29, or has IPv6, or a member but the build's holder
// and relay. finch's inspect names no driver; its network is checked by the
// rest.
func (b *build) checkNetwork() error {
	out, err := runCLI("network", "inspect", b.isolatedNetwork)
	if err != nil {
		return fmt.Errorf("build link: inspecting network %s: %w", b.isolatedNetwork, err)
	}
	if bad := networkProblem(out, b.subnet.CIDR); bad != "" {
		return linkError(partNetwork, "the runtime changed what warden asked for; "+
			"check its network defaults", "network %s has %s", b.isolatedNetwork, bad)
	}
	members, err := listNames("container", "ls", "-a", "--filter",
		"network="+b.isolatedNetwork, "--format", "{{.Names}}")
	if err != nil {
		return fmt.Errorf("build link: listing the members of network %s: %w",
			b.isolatedNetwork, withStderr(err))
	}
	for _, m := range members {
		if m != holderName(b.buildID) && m != relayName(b.buildID) {
			return linkError(partNetwork, "remove "+printable(m)+" from the network; "+
				"warden clean removes a build's leftovers",
				"network %s has member %s", b.isolatedNetwork, printable(m))
		}
	}
	return nil
}

// networkProblem is what is wrong with a network as inspect printed it, for
// the build's subnet cidr: "" when nothing is.
func networkProblem(out, cidr string) string {
	var nets []networkInspection
	if err := json.Unmarshal([]byte(out), &nets); err != nil || len(nets) != 1 {
		return "an inspect warden cannot read: " + printable(firstLine([]byte(out)))
	}
	n := nets[0]
	if n.Driver != "" && n.Driver != "bridge" {
		return "driver " + printable(n.Driver)
	}
	var subnets []string
	for _, c := range n.IPAM.Config {
		subnets = append(subnets, c.Subnet)
	}
	for _, s := range n.Subnets {
		subnets = append(subnets, s.Subnet)
	}
	if n.EnableIPv6 || n.IPv6Enabled || slices.ContainsFunc(subnets, func(s string) bool {
		return strings.Contains(s, ":")
	}) {
		return "IPv6 enabled"
	}
	for _, s := range subnets {
		if s != cidr {
			return "subnet " + printable(s)
		}
	}
	if len(subnets) == 0 {
		return "no subnet"
	}
	return ""
}

// The names of a build's holder and relay containers.
func holderName(buildID string) string { return "warden-holder-" + buildID }
func relayName(buildID string) string  { return "warden-relay-" + buildID }

// containerInspection is the part of docker's and podman's container
// inspect the check reads; EffectiveCaps is podman's, which counts what its
// containers.conf adds.
type containerInspection struct {
	HostConfig struct {
		Privileged                             bool
		CapAdd, CapDrop, SecurityOpt           []string
		Devices                                []struct{ PathOnHost string }
		PidMode, IpcMode, UTSMode, NetworkMode string
	}
	Mounts        []struct{ Type, Source, Destination string }
	EffectiveCaps []string
}

// nativeInspection is finch's (nerdctl's) native inspect: the OCI spec the
// container will run with.
type nativeInspection struct {
	Spec struct {
		Process struct {
			NoNewPrivileges bool `json:"noNewPrivileges"`
			Capabilities    struct{ Bounding, Effective []string }
		}
		Mounts []struct{ Type, Source, Destination string }
		Linux  struct {
			Namespaces []struct{ Type, Path string }
			Devices    []struct{ Path string }
		}
	}
}

// containerFix is the fix for a build container the runtime created
// otherwise than warden asked.
const containerFix = "remove the runtime default that adds it " +
	"(podman: containers.conf, [containers])"

// forbiddenCaps are the capabilities the build container must not hold:
// NET_RAW's packet sockets bypass netfilter, and NET_ADMIN changes it.
var forbiddenCaps = []string{"CAP_NET_RAW", "CAP_NET_ADMIN"}

// checkContainer refuses the build when the runtime created its container
// otherwise than createBuildContainer asked, whatever its defaults add.
func (b *build) checkContainer() error {
	name := buildContainerName(b.buildID)
	volumes, err := b.imageVolumes()
	if err != nil {
		return err
	}
	args := []string{"container", "inspect", name}
	if b.d.runtime == "finch" {
		args = []string{"container", "inspect", "--mode=native", name}
	}
	out, err := runCLI(args...)
	if err != nil {
		return fmt.Errorf("build link: inspecting %s: %w", name, err)
	}
	var bad string
	if b.d.runtime == "finch" {
		bad = nativeProblem(out, volumes)
	} else {
		bad = containerProblem(out, volumes)
	}
	if bad != "" {
		return linkError(partContainer, containerFix,
			"the runtime created %s with %s", name, bad)
	}
	return nil
}

// imageVolumes are the base image's VOLUME paths: the only mounts the build
// container may have, as its own anonymous volumes.
func (b *build) imageVolumes() ([]string, error) {
	out, err := runCLI("image", "inspect", "--format", "{{json .Config.Volumes}}",
		b.baseImage)
	if err != nil {
		return nil, fmt.Errorf("build link: inspecting image %s: %w", b.baseImage, err)
	}
	var vols map[string]any
	if out != "" && out != "null" {
		if err := json.Unmarshal([]byte(out), &vols); err != nil {
			return nil, fmt.Errorf("build link: reading image %s's volumes %q: %w",
				b.baseImage, out, err)
		}
	}
	var paths []string
	for p := range vols {
		paths = append(paths, p)
	}
	return paths, nil
}

// containerProblem is what is wrong with a docker or podman build container
// as inspect printed it: "" when nothing is.
func containerProblem(out string, volumes []string) string {
	var cs []containerInspection
	if err := json.Unmarshal([]byte(out), &cs); err != nil || len(cs) != 1 {
		return "an inspect warden cannot read: " + printable(firstLine([]byte(out)))
	}
	c := cs[0]
	h := c.HostConfig
	if h.Privileged {
		return "privileged"
	}
	if bad := capsProblem(c); bad != "" {
		return bad
	}
	if !slices.ContainsFunc(h.SecurityOpt, func(o string) bool {
		return o == "no-new-privileges" || o == "no-new-privileges:true" ||
			o == "no-new-privileges=true"
	}) {
		return "no-new-privileges off"
	}
	for _, m := range c.Mounts {
		if m.Type != "volume" || !slices.Contains(volumes, m.Destination) {
			return "mount " + printable(m.Source) + " on " + printable(m.Destination)
		}
	}
	if len(h.Devices) > 0 {
		return "device " + printable(h.Devices[0].PathOnHost)
	}
	return namespacesProblem(h.PidMode, h.IpcMode, h.UTSMode, h.NetworkMode)
}

// capsProblem names a forbidden capability the container holds: podman's
// EffectiveCaps count what its containers.conf adds; docker's default set
// holds NET_RAW unless it is dropped, and NET_ADMIN only when it is added.
func capsProblem(c containerInspection) string {
	for _, cap := range forbiddenCaps {
		short := strings.TrimPrefix(cap, "CAP_")
		held := hasCap(c.HostConfig.CapAdd, cap) || hasCap(c.EffectiveCaps, cap)
		if c.EffectiveCaps == nil && short == "NET_RAW" {
			held = held || !hasCap(c.HostConfig.CapDrop, cap)
		}
		if held {
			return "capability " + short
		}
	}
	return ""
}

// namespacesProblem names a namespace the container shares with the host or
// another container, or a network other than the holder's.
func namespacesProblem(pid, ipc, uts, network string) string {
	for _, ns := range []struct{ name, mode string }{{"PID", pid}, {"IPC", ipc},
		{"UTS", uts}} {
		if ns.mode == "host" || strings.HasPrefix(ns.mode, "container:") {
			return ns.name + " namespace shared"
		}
	}
	if !strings.HasPrefix(network, "container:") {
		return "network " + printable(network)
	}
	return ""
}

// hasCap reports whether caps holds cap, written with or without its CAP_
// prefix, or ALL.
func hasCap(caps []string, cap string) bool {
	return slices.ContainsFunc(caps, func(c string) bool {
		c = strings.ToUpper(c)
		return c == cap || "CAP_"+c == cap || c == "ALL"
	})
}

// finchOwnMounts are the mounts every finch (nerdctl) container has: its
// kernel filesystems, and the files the runtime writes for its network.
var finchOwnMounts = []string{"/proc", "/dev", "/dev/pts", "/dev/shm", "/dev/mqueue",
	"/sys", "/sys/fs/cgroup", "/etc/resolv.conf", "/etc/hosts", "/etc/hostname"}

// finchOwnDevices are the devices containerd gives every container.
var finchOwnDevices = []string{"/dev/null", "/dev/zero", "/dev/full", "/dev/random",
	"/dev/urandom", "/dev/tty", "/dev/console", "/dev/ptmx"}

// nativeProblem is containerProblem for finch's native inspect.
func nativeProblem(out string, volumes []string) string {
	var cs []nativeInspection
	if err := json.Unmarshal([]byte(out), &cs); err != nil || len(cs) != 1 {
		return "an inspect warden cannot read: " + printable(firstLine([]byte(out)))
	}
	s := cs[0].Spec
	for _, cap := range forbiddenCaps {
		if hasCap(s.Process.Capabilities.Effective, cap) ||
			hasCap(s.Process.Capabilities.Bounding, cap) {
			return "capability " + strings.TrimPrefix(cap, "CAP_")
		}
	}
	if !s.Process.NoNewPrivileges {
		return "no-new-privileges off"
	}
	for _, m := range s.Mounts {
		if !slices.Contains(finchOwnMounts, m.Destination) &&
			!slices.Contains(volumes, m.Destination) {
			return "mount " + printable(m.Source) + " on " + printable(m.Destination)
		}
	}
	for _, d := range s.Linux.Devices {
		if !slices.Contains(finchOwnDevices, d.Path) {
			return "device " + printable(d.Path)
		}
	}
	return nativeNamespacesProblem(s.Linux.Namespaces)
}

// nativeNamespacesProblem is namespacesProblem for an OCI spec's namespaces:
// one with a path is joined, not the container's own.
func nativeNamespacesProblem(namespaces []struct{ Type, Path string }) string {
	mode := map[string]string{}
	for _, ns := range namespaces {
		mode[ns.Type] = "private"
		if ns.Path != "" {
			mode[ns.Type] = "container:" + ns.Path
		}
	}
	for _, t := range []string{"pid", "ipc", "uts"} {
		if mode[t] == "" {
			mode[t] = "host"
		}
	}
	if mode["network"] == "private" {
		return "network of its own"
	}
	return namespacesProblem(mode["pid"], mode["ipc"], mode["uts"], mode["network"])
}

// doctorLinkLines prints doctor's line for each part of the build link
// (DRV-82): the engine as checked now, each part made per build as checked by
// each build, never as sound, since doctor has no build to read it in.
func doctorLinkLines(w io.Writer, e engine) {
	fmt.Fprintf(w, "build link: %s: sound (%s)\n", partEngine, printable(e.endpoint))
	for _, p := range madePerBuild {
		fmt.Fprintf(w, "build link: %s: made by each build and checked before it "+
			"starts\n", p)
	}
}
