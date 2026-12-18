package container

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/buildwarden/buildwarden/driver"
	"github.com/buildwarden/buildwarden/driver/drivercmd"
)

// TestMain gives every test a local engine, so that none reads the
// machine's own docker context or podman connection: tests of the engine
// set the variables they are about.
func TestMain(m *testing.M) {
	os.Setenv("DOCKER_HOST", "unix:///var/run/docker.sock")
	os.Setenv("CONTAINER_HOST", "unix:///run/podman/podman.sock")
	os.Unsetenv("DOCKER_CONTEXT")
	os.Unsetenv("CONTAINER_CONNECTION")
	os.Exit(m.Run())
}

// linkLines are doctor's lines for the build link with the engine at
// endpoint.
func linkLines(endpoint string) string {
	var b bytes.Buffer
	doctorLinkLines(&b, engine{endpoint: endpoint})
	return b.String()
}

// withoutLinkLines is doctor's output without its build link lines, for the
// tests of what comes before them.
func withoutLinkLines(out string) string {
	var keep []string
	for _, l := range strings.SplitAfter(out, "\n") {
		if !strings.HasPrefix(l, "build link: ") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "")
}

// wantLinkError checks err is the build link's fixable error for part, with
// msg in its message and fix in its fix.
func wantLinkError(t *testing.T, err error, part, msg, fix string) {
	t.Helper()
	var fe *driver.FixableError
	if !errors.As(err, &fe) {
		t.Fatalf("err = %v, want the fixable build link: %s error", err, part)
	}
	if !strings.HasPrefix(fe.Error(), "build link: "+part+": ") ||
		!strings.Contains(fe.Error(), msg) || !strings.Contains(fe.Fix, fix) {
		t.Errorf("error %q, fix %q; want build link: %s: ...%s..., fix ...%s...",
			fe.Error(), fe.Fix, part, msg, fix)
	}
}

// Each form decision 3 names: an endpoint on this machine is local, any
// other is not.
func TestEngineEndpointClassified(t *testing.T) {
	for ep, local := range map[string]bool{
		"unix:///var/run/docker.sock":              true,
		"unix:///Users/me/.docker/run/docker.sock": true,
		"npipe:////./pipe/docker_engine":           true,
		"npipe:////./pipe/podman-machine-default":  true,
		"fd://": true,
		"ssh://core@127.0.0.1:53685/run/user/501/podman.sock": true,
		"ssh://user@localhost:2222/run/podman/podman.sock":    true,
		"tcp://127.0.0.1:2375":                                true,
		"tcp://[::1]:2375":                                    true,
		"tcp://build.example:2376":                            false,
		"tcp://10.0.0.5:2375":                                 false,
		"ssh://me@buildhost/run/docker.sock":                  false,
		"ssh://me@192.168.1.9:22/run/podman/podman.sock":      false,
		"http://127.0.0.1.example:2375":                       false,
		"":                                                    false,
		"/var/run/docker.sock":                                false,
	} {
		if got := classify(engine{endpoint: ep}).local; got != local {
			t.Errorf("%q local = %v, want %v", ep, got, local)
		}
	}
}

// docker's engine is DOCKER_HOST's, else its current context's, as docker
// resolves it; a remote one is refused with the fix for where it came from.
func TestDockerEngine(t *testing.T) {
	t.Run("DOCKER_HOST", func(t *testing.T) {
		t.Setenv("DOCKER_HOST", "tcp://build.example:2376")
		_, err := checkEngineLink("docker")
		wantLinkError(t, err, partEngine, "the docker engine is at tcp://build.example:2376 "+
			"(DOCKER_HOST), not on this machine", "use an engine on this machine: unset DOCKER_HOST")
	})
	context := func(t *testing.T, printed string) {
		t.Helper()
		t.Setenv("DOCKER_HOST", "")
		dockerOnPath(t, `"context inspect") echo '`+printed+`' ;;`)
	}
	t.Run("current context", func(t *testing.T) {
		context(t, "remote ssh://me@buildhost")
		_, err := checkEngineLink("docker")
		wantLinkError(t, err, partEngine, "at ssh://me@buildhost (docker's current "+
			"context remote)", "docker context use default")
	})
	t.Run("DOCKER_CONTEXT", func(t *testing.T) {
		context(t, "remote tcp://10.0.0.5:2375")
		t.Setenv("DOCKER_CONTEXT", "remote")
		_, err := checkEngineLink("docker")
		wantLinkError(t, err, partEngine, "(DOCKER_CONTEXT names the context remote)",
			"unset DOCKER_CONTEXT, or set it to a context on this machine")
	})
	t.Run("a local context", func(t *testing.T) {
		context(t, "desktop-linux unix:///Users/me/.docker/run/docker.sock")
		if e, err := checkEngineLink("docker"); err != nil ||
			e.endpoint != "unix:///Users/me/.docker/run/docker.sock" {
			t.Errorf("checkEngineLink = %+v, %v; want the context's socket", e, err)
		}
	})
	t.Run("unreadable", func(t *testing.T) {
		context(t, "")
		_, err := checkEngineLink("docker")
		wantLinkError(t, err, partEngine, "could not tell where the docker engine is",
			"check the runtime: docker context inspect")
	})
}

// podman's engine is CONTAINER_HOST's, else CONTAINER_CONNECTION's
// connection, else, where podman is a client of its machine, the default
// connection; on Linux with neither, podman is its own engine.
func TestPodmanEngine(t *testing.T) {
	t.Run("CONTAINER_HOST", func(t *testing.T) {
		t.Setenv("CONTAINER_HOST", "ssh://me@buildhost/run/podman/podman.sock")
		_, err := checkEngineLink("podman")
		wantLinkError(t, err, partEngine, "(CONTAINER_HOST), not on this machine",
			"unset CONTAINER_HOST")
	})
	connections := func(t *testing.T, remote bool) {
		t.Helper()
		if runtime.GOOS == "windows" {
			t.Skip("the fake runtime is a POSIX shell script")
		}
		t.Setenv("CONTAINER_HOST", "")
		old := podmanRunsLocally
		podmanRunsLocally = !remote
		t.Cleanup(func() { podmanRunsLocally = old })
		dir := t.TempDir()
		writeScript(t, filepath.Join(dir, "podman"), "#!/bin/sh\n"+
			"printf 'podman-machine-default\\tssh://core@127.0.0.1:53685/run/podman.sock\\ttrue\\n'\n"+
			"printf 'farm\\tssh://me@192.168.1.9:22/run/podman.sock\\tfalse\\n'\n")
		t.Setenv("PATH", dir)
	}
	t.Run("default connection", func(t *testing.T) {
		connections(t, true)
		if e, err := checkEngineLink("podman"); err != nil ||
			e.from != "podman's default connection podman-machine-default" {
			t.Errorf("checkEngineLink = %+v, %v; want the machine's connection", e, err)
		}
	})
	t.Run("CONTAINER_CONNECTION", func(t *testing.T) {
		connections(t, false)
		t.Setenv("CONTAINER_CONNECTION", "farm")
		_, err := checkEngineLink("podman")
		wantLinkError(t, err, partEngine, "at ssh://me@192.168.1.9:22/run/podman.sock "+
			"(CONTAINER_CONNECTION names the connection farm)",
			"unset CONTAINER_CONNECTION, or set it to a connection on this machine")
	})
	t.Run("a connection podman does not have", func(t *testing.T) {
		connections(t, true)
		t.Setenv("CONTAINER_CONNECTION", "gone")
		_, err := checkEngineLink("podman")
		wantLinkError(t, err, partEngine, "names the connection gone, which podman "+
			"does not have", "podman system connection list")
	})
	t.Run("on Linux", func(t *testing.T) {
		t.Setenv("CONTAINER_HOST", "")
		old := podmanRunsLocally
		podmanRunsLocally = true
		t.Cleanup(func() { podmanRunsLocally = old })
		t.Setenv("PATH", t.TempDir()) // nothing is run
		if e, err := checkEngineLink("podman"); err != nil || !e.local {
			t.Errorf("checkEngineLink = %+v, %v; want podman on this machine", e, err)
		}
	})
}

// run's probe refuses a remote engine before anything is created, and
// doctor is blocked by it.
func TestRemoteEngineRefusedByTheProbeAndDoctor(t *testing.T) {
	log := dockerOnPath(t, dockerAnswers)
	t.Setenv("DOCKER_HOST", "tcp://build.example:2376")
	start := &driver.Start{Contract: 1, BuildID: "k3v9x2ab", Mode: driver.ModeBuild,
		GuestOS: "linux", TempDir: t.TempDir(), Args: []string{"--runtime=docker"},
		Probe: true}
	var out bytes.Buffer
	_, err := drivercmd.Call(context.Background(), Driver(), drivercmd.CmdRun,
		&drivercmd.Request{Start: start,
			Streams: drivercmd.Streams{Stderr: &out}}, nil)
	wantLinkError(t, err, partEngine, "the docker engine is at tcp://build.example:2376",
		"unset DOCKER_HOST")
	if calls, _ := os.ReadFile(log); strings.Contains(string(calls), "create") ||
		strings.Contains(string(calls), "run") {
		t.Errorf("the probe ran %q", calls)
	}
	res, dout, err := callContainer(t, drivercmd.CmdDoctor, &drivercmd.Request{Contract: 1,
		Args: []string{"--runtime=docker"}})
	wantLinkError(t, err, partEngine, "tcp://build.example:2376", "unset DOCKER_HOST")
	if res != nil && !res.Blocked && strings.Contains(dout, "ok") {
		t.Errorf("doctor = %+v, %q; want blocked", res, dout)
	}
	// A remote engine that does not answer is refused as remote, not
	// reported as a runtime that is not running: its version is not asked.
	log = dockerOnPath(t, `"version --format") exit 1 ;;`)
	_, _, err = callContainer(t, drivercmd.CmdDoctor, &drivercmd.Request{Contract: 1,
		Args: []string{"--runtime=docker"}})
	wantLinkError(t, err, partEngine, "tcp://build.example:2376", "unset DOCKER_HOST")
	if calls, _ := os.ReadFile(log); strings.Contains(string(calls), "version") {
		t.Errorf("doctor asked a remote engine %q", calls)
	}
}

// doctor reports the engine as sound and every part made per build as
// checked by each build, never as sound (DRV-82).
func TestDoctorLinkLines(t *testing.T) {
	want := "build link: engine: sound (unix:///var/run/docker.sock)\n" +
		"build link: build network: made by each build and checked before it starts\n" +
		"build link: build namespace: made by each build and checked before it starts\n" +
		"build link: build container: made by each build and checked before it starts\n" +
		"build link: relay namespace: made by each build and checked before it starts\n"
	if got := linkLines("unix:///var/run/docker.sock"); got != want {
		t.Errorf("doctor's lines:\n%s\nwant:\n%s", got, want)
	}
}

// The build namespace's rules: the runtime's flushed in both backends,
// IPv6 off and dropped, the relay's guest ports alone, docker's resolver
// dropped, nothing inbound but replies (decisions 5 and 6).
func TestBuildNamespaceScript(t *testing.T) {
	s := buildNamespaceScript("100.64.87.2")
	for _, want := range []string{
		"nft flush ruleset",
		"iptables-legacy -t $t -F",
		"ip6tables-legacy -t $t -F",
		"echo 1 > \"$f\"",
		"ip6tables -P OUTPUT DROP",
		"-p udp --dport 53 -j DNAT --to-destination 100.64.87.2:53",
		"-p tcp --dport 443 -j DNAT --to-destination 100.64.87.2:443",
		"-A OUTPUT -o lo -d 127.0.0.11 -j DROP\niptables -A OUTPUT -o lo -j ACCEPT",
		"-d 100.64.87.2 -p udp --dport 53 -j ACCEPT",
		"-d 100.64.87.2 -p tcp -m multiport --dports 53,80,443,8300 -j ACCEPT",
		"iptables -P OUTPUT DROP",
		"iptables -P INPUT DROP",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the build namespace's script lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "8301") || strings.Contains(s, "-d 127.0.0.0/8 -j ACCEPT") {
		t.Errorf("the build namespace's script opens the claim port or 127/8:\n%s", s)
	}
}

// The relay's namespace: IPv6 off, its own resolvers on port 53, and
// GUEST-46's host-mode list and every build's block refused (decision 7).
func TestRelayNamespaceScript(t *testing.T) {
	s := relayNamespaceScript()
	for _, want := range []string{"ip6tables -P OUTPUT DROP",
		"-A OUTPUT -o lo -j ACCEPT", "--ctstate ESTABLISHED -j ACCEPT",
		`-d "$ns" -p udp --dport 53 -j ACCEPT`, "10.0.0.0/8", "172.16.0.0/12",
		"192.168.0.0/16", "169.254.0.0/16", "100.100.100.200/32", "100.64.87.0/24",
		`-d "$n" -j REJECT`, dumpScript} {
		if !strings.Contains(s, want) {
			t.Errorf("the relay namespace's script lacks %q", want)
		}
	}
	// The resolvers are accepted before the refused blocks: podman's is the
	// build network's gateway.
	if strings.Index(s, "--dport 53") > strings.Index(s, "-j REJECT") {
		t.Error("the relay's resolvers come after the refused blocks")
	}
}

func readTestdata(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A namespace read as the sidecar left it is sound; a rule added or gone,
// or IPv6 on, is not. The dumps are docker 29.9's and podman 4.9's, whose
// build namespaces after the script equal a namespace of their own with it.
func TestNamespaceDumps(t *testing.T) {
	for _, rt := range []string{"docker", "podman"} {
		ref := parseDump(readTestdata(t, "buildlink-dump-"+rt+"-reference.txt"))
		got := parseDump(readTestdata(t, "buildlink-dump-"+rt+"-build.txt"))
		if bad := compareDump("the build's namespace", got, ref); bad != "" {
			t.Errorf("%s: %s", rt, bad)
		}
		if !slices.ContainsFunc(got.rules, func(r string) bool {
			return strings.Contains(r, "policy drop")
		}) {
			t.Errorf("%s: the dump has no drop policy: %v", rt, got.rules)
		}
		extra := got
		extra.rules = append(slices.Clone(got.rules), "nft: ip daddr 1.1.1.1 counter accept")
		if bad := compareDump("the build's namespace", extra, ref); bad !=
			"the build's namespace has a rule warden did not add: nft: ip daddr 1.1.1.1 "+
				"counter accept" {
			t.Errorf("%s: an extra rule: %q", rt, bad)
		}
		gone := got
		gone.rules = got.rules[1:]
		if bad := compareDump("the build's namespace", gone, ref); !strings.Contains(bad,
			"lacks a rule warden added") {
			t.Errorf("%s: a rule gone: %q", rt, bad)
		}
		relay := parseDump(readTestdata(t, "buildlink-dump-"+rt+"-relay.txt"))
		if bad := compareDump("the relay's namespace", relay, relay); bad != "" {
			t.Errorf("%s relay: %s", rt, bad)
		}
	}
}

// A dump's counters and the save tools' dated comments are not compared,
// and an interface whose IPv6 is on is named.
func TestParseDump(t *testing.T) {
	a := parseDump("## iptables-legacy\n# Generated by iptables-save v1.8.11 on Thu\n" +
		"*nat\n:OUTPUT ACCEPT [12:720]\nCOMMIT\n# Completed on Thu\n## ipv6\n" +
		"/proc/sys/net/ipv6/conf/all/disable_ipv6 1\n/proc/sys/net/ipv6/conf/eth0/disable_ipv6 0\n")
	b := parseDump("## iptables-legacy\n# Generated by iptables-save v1.8.11 on Fri\n" +
		"*nat\n:OUTPUT ACCEPT [0:0]\nCOMMIT\n")
	if !slices.Equal(a.rules, b.rules) {
		t.Errorf("rules %v and %v differ", a.rules, b.rules)
	}
	if bad := compareDump("ns", a, b); bad != "ns has IPv6 enabled (eth0)" {
		t.Errorf("compareDump = %q", bad)
	}
}

// The build network as docker and podman report it is sound; IPv6, another
// subnet or driver is not.
func TestNetworkProblem(t *testing.T) {
	for _, rt := range []string{"docker", "podman"} {
		out := readTestdata(t, "buildlink-network-"+rt+".json")
		if bad := networkProblem(out, "100.64.87.8/29"); bad != "" {
			t.Errorf("%s: %s", rt, bad)
		}
		if bad := networkProblem(out, "100.64.87.16/29"); bad != "subnet 100.64.87.8/29" {
			t.Errorf("%s, another subnet: %q", rt, bad)
		}
	}
	for out, want := range map[string]string{
		`[{"Name":"warden-x","IPAM":{"Config":[{"Subnet":"100.64.87.8/29"}]}}]`: "",
		`[{"Name":"warden-x","IPAM":{"Config":[{"Subnet":"100.64.87.8/29"},` +
			`{"Subnet":"fd77:7761:7264::/64"}]}}]`: "IPv6 enabled",
		`[{"Driver":"bridge","EnableIPv6":true,"IPAM":{"Config":[{"Subnet":"100.64.87.8/29"}]}}]`: "IPv6 enabled",
		`[{"driver":"bridge","ipv6_enabled":true,"subnets":[{"subnet":"100.64.87.8/29"}]}]`:       "IPv6 enabled",
		`[{"Driver":"macvlan","IPAM":{"Config":[{"Subnet":"100.64.87.8/29"}]}}]`:                  "driver macvlan",
		`[{"Driver":"bridge"}]`: "no subnet",
		`not json`:              `an inspect warden cannot read: not json`,
	} {
		if got := networkProblem(out, "100.64.87.8/29"); got != want {
			t.Errorf("networkProblem(%s) = %q, want %q", out, got, want)
		}
	}
}

// The build container as docker and podman create it (an image with a
// VOLUME) is sound; each thing decision 4 forbids is named.
func TestContainerProblem(t *testing.T) {
	vols := []string{"/var/lib/postgresql/data"}
	for _, rt := range []string{"docker", "podman"} {
		out := readTestdata(t, "buildlink-container-"+rt+".json")
		if bad := containerProblem(out, vols); bad != "" {
			t.Errorf("%s: %s", rt, bad)
		}
		if bad := containerProblem(out, nil); !strings.HasPrefix(bad, "mount ") ||
			!strings.HasSuffix(bad, " on /var/lib/postgresql/data") {
			t.Errorf("%s, a volume the image does not declare: %q", rt, bad)
		}
	}
	base := `"NetworkMode":"container:abc","SecurityOpt":["no-new-privileges"]`
	for hc, want := range map[string]string{
		`"CapDrop":["NET_RAW"],` + base: "",
		`"CapDrop":["ALL"],` + base:     "",
		base:                            "capability NET_RAW",
		`"CapDrop":["NET_RAW"],"CapAdd":["NET_ADMIN"],` + base:                           "capability NET_ADMIN",
		`"CapDrop":["NET_RAW"],"Privileged":true,` + base:                                "privileged",
		`"CapDrop":["NET_RAW"],"NetworkMode":"container:abc"`:                            "no-new-privileges off",
		`"CapDrop":["NET_RAW"],"PidMode":"host",` + base:                                 "PID namespace shared",
		`"CapDrop":["NET_RAW"],"IpcMode":"container:x",` + base:                          "IPC namespace shared",
		`"CapDrop":["NET_RAW"],"UTSMode":"host",` + base:                                 "UTS namespace shared",
		`"CapDrop":["NET_RAW"],"Devices":[{"PathOnHost":"/dev/fuse"}],` + base:           "device /dev/fuse",
		`"CapDrop":["NET_RAW"],"SecurityOpt":["no-new-privileges"],"NetworkMode":"host"`: "network host",
	} {
		out := `[{"HostConfig":{` + hc + `}}]`
		if got := containerProblem(out, nil); got != want {
			t.Errorf("containerProblem(%s) = %q, want %q", hc, got, want)
		}
	}
	// podman counts what containers.conf adds in EffectiveCaps.
	out := `[{"HostConfig":{` + base + `},"EffectiveCaps":["CAP_CHOWN","CAP_NET_RAW"]}]`
	if got := containerProblem(out, nil); got != "capability NET_RAW" {
		t.Errorf("podman's effective NET_RAW: %q", got)
	}
	out = `[{"HostConfig":{` + base + `},"Mounts":[{"Type":"bind","Source":"/home",` +
		`"Destination":"/home"}]}]`
	if got := containerProblem(`[{"HostConfig":{"CapDrop":["NET_RAW"],`+base+`},`+
		`"Mounts":[{"Type":"bind","Source":"/home","Destination":"/home"}]}]`, nil); got !=
		"mount /home on /home" {
		t.Errorf("a host mount: %q (%s)", got, out)
	}
}

// finch's container is read from the OCI spec its native inspect gives.
func TestNativeProblem(t *testing.T) {
	spec := func(caps, nnp, mounts, devices, ns string) string {
		return `[{"Spec":{"process":{"noNewPrivileges":` + nnp + `,"capabilities":` +
			`{"bounding":[` + caps + `],"effective":[` + caps + `]}},"mounts":[` + mounts +
			`],"linux":{"devices":[` + devices + `],"namespaces":[` + ns + `]}}}]`
	}
	caps := `"CAP_CHOWN","CAP_KILL"`
	mounts := `{"destination":"/proc","type":"proc","source":"proc"},` +
		`{"destination":"/etc/resolv.conf","type":"bind","source":"/var/lib/nerdctl/x/resolv.conf"},` +
		`{"destination":"/data","type":"bind","source":"/var/lib/nerdctl/volumes/y/_data"}`
	ns := `{"type":"pid"},{"type":"ipc"},{"type":"uts"},{"type":"mount"},` +
		`{"type":"network","path":"/proc/42/ns/net"}`
	vols := []string{"/data"}
	for in, want := range map[string]string{
		spec(caps, "true", mounts, `{"path":"/dev/null"}`, ns):                                            "",
		spec(caps+`,"CAP_NET_RAW"`, "true", mounts, "", ns):                                               "capability NET_RAW",
		spec(caps, "false", mounts, "", ns):                                                               "no-new-privileges off",
		spec(caps, "true", mounts+`,{"destination":"/mnt","source":"/Users"}`, "", ns):                    "mount /Users on /mnt",
		spec(caps, "true", mounts, `{"path":"/dev/kvm"}`, ns):                                             "device /dev/kvm",
		spec(caps, "true", mounts, "", `{"type":"ipc"},{"type":"uts"},{"type":"network","path":"/x"}`):    "PID namespace shared",
		spec(caps, "true", mounts, "", `{"type":"pid"},{"type":"ipc"},{"type":"uts"},{"type":"network"}`): "network of its own",
	} {
		if got := nativeProblem(in, vols); got != want {
			t.Errorf("nativeProblem = %q, want %q\n%s", got, want, in)
		}
	}
}

// The build container is created without NET_RAW and with no way to gain a
// privilege (decision 4).
func TestBuildContainerCreatedWithoutNetRaw(t *testing.T) {
	_, log := fakeCLI(t, `"container create") echo created ;;`)
	b := &build{d: &runner{runtime: "docker"}, buildID: "k3v9x2ab",
		holderContainer: "h", baseImage: "alpine:3.22",
		subnet: subnet{RelayIP: "100.64.87.2"}}
	if err := b.createBuildContainer(false); err != nil {
		t.Fatal(err)
	}
	calls, _ := os.ReadFile(log)
	if !strings.Contains(string(calls), "container create --cap-drop NET_RAW "+
		"--security-opt no-new-privileges --name warden-build-k3v9x2ab "+
		"--network container:h --user 0") {
		t.Errorf("create ran %q", calls)
	}
}
