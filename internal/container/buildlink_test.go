package container

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/lesiw/ctrctl"

	"github.com/buildwarden/buildwarden/driver"
	"github.com/buildwarden/buildwarden/driver/drivercmd"
)

// TestMain gives every test a local engine, so that none reads the
// machine's own docker context or podman connection: tests of the engine
// set the variables they are about. It also gives them a stand-in for the
// guest file a test build does not embed (TestNoGuestFiles takes it away).
func TestMain(m *testing.M) {
	os.Setenv("DOCKER_HOST", "unix:///var/run/docker.sock")
	os.Setenv("CONTAINER_HOST", "unix:///run/podman/podman.sock")
	os.Unsetenv("DOCKER_CONTEXT")
	os.Unsetenv("CONTAINER_CONNECTION")
	guestFiles = func() ([]byte, error) { return standInWardenIO, nil }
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
// connection, else, whenever podman is a client of a service, the default
// connection: always on macOS and Windows, and on Linux when podman says so
// (podman-remote, or containers.conf's [engine] remote = true); otherwise
// podman is its own engine.
func TestPodmanEngine(t *testing.T) {
	t.Run("CONTAINER_HOST", func(t *testing.T) {
		t.Setenv("CONTAINER_HOST", "ssh://me@buildhost/run/podman/podman.sock")
		_, err := checkEngineLink("podman")
		wantLinkError(t, err, partEngine, "(CONTAINER_HOST), not on this machine",
			"unset CONTAINER_HOST")
	})
	// podman answers its mode query with info, and lists connections with
	// def as the default; alwaysRemote is podmanAlwaysRemote. The calls go
	// to the returned log.
	podman := func(t *testing.T, alwaysRemote bool, info, def string) (log string) {
		t.Helper()
		if runtime.GOOS == "windows" {
			t.Skip("the fake runtime is a POSIX shell script")
		}
		t.Setenv("CONTAINER_HOST", "")
		old := podmanAlwaysRemote
		podmanAlwaysRemote = alwaysRemote
		t.Cleanup(func() { podmanAlwaysRemote = old })
		dir := t.TempDir()
		log = filepath.Join(dir, "calls")
		writeScript(t, filepath.Join(dir, "podman"), "#!/bin/sh\necho \"$*\" >> '"+log+"'\n"+
			"case \"$1\" in\ninfo) "+info+" ;;\n*)\n"+
			"printf 'podman-machine-default\\tssh://core@127.0.0.1:53685/run/podman.sock\\t"+
			strconv.FormatBool(def == "podman-machine-default")+"\\n'\n"+
			"printf 'farm\\tssh://me@192.168.1.9:22/run/podman.sock\\t"+
			strconv.FormatBool(def == "farm")+"\\n' ;;\nesac\n")
		t.Setenv("PATH", dir)
		return log
	}
	t.Run("default connection", func(t *testing.T) {
		log := podman(t, true, "exit 1", "podman-machine-default")
		if e, err := checkEngineLink("podman"); err != nil ||
			e.from != "podman's default connection podman-machine-default" {
			t.Errorf("checkEngineLink = %+v, %v; want the machine's connection", e, err)
		}
		if calls, _ := os.ReadFile(log); strings.Contains(string(calls), "info") {
			t.Errorf("podman, always remote here, was asked its mode: %q", calls)
		}
	})
	t.Run("CONTAINER_CONNECTION", func(t *testing.T) {
		podman(t, false, "echo false", "podman-machine-default")
		t.Setenv("CONTAINER_CONNECTION", "farm")
		_, err := checkEngineLink("podman")
		wantLinkError(t, err, partEngine, "at ssh://me@192.168.1.9:22/run/podman.sock "+
			"(CONTAINER_CONNECTION names the connection farm)",
			"unset CONTAINER_CONNECTION, or set it to a connection on this machine")
	})
	t.Run("a connection podman does not have", func(t *testing.T) {
		podman(t, true, "exit 1", "podman-machine-default")
		t.Setenv("CONTAINER_CONNECTION", "gone")
		_, err := checkEngineLink("podman")
		wantLinkError(t, err, partEngine, "names the connection gone, which podman "+
			"does not have", "podman system connection list")
	})
	t.Run("on Linux, podman itself", func(t *testing.T) {
		podman(t, false, "echo false", "farm")
		if e, err := checkEngineLink("podman"); err != nil || !e.local ||
			e.endpoint != "podman on this machine" {
			t.Errorf("checkEngineLink = %+v, %v; want podman on this machine", e, err)
		}
	})
	t.Run("on Linux, a client of its default connection", func(t *testing.T) {
		podman(t, false, "echo true", "farm")
		_, err := checkEngineLink("podman")
		wantLinkError(t, err, partEngine, "the podman engine is at "+
			"ssh://me@192.168.1.9:22/run/podman.sock (podman's default connection farm), "+
			"not on this machine", "podman system connection default")
		podman(t, false, "echo true", "podman-machine-default")
		if e, err := checkEngineLink("podman"); err != nil || !e.local {
			t.Errorf("checkEngineLink = %+v, %v; want the local connection", e, err)
		}
	})
	// podman-remote, or remote = true, with no connection added reaches the
	// service's default socket, as podman itself does (f9).
	t.Run("on Linux, a client with no connection", func(t *testing.T) {
		podman(t, false, "echo true", "")
		t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
		want := "unix:///run/user/1000/podman/podman.sock"
		if os.Geteuid() == 0 {
			want = "unix:///run/podman/podman.sock"
		}
		if e, err := checkEngineLink("podman"); err != nil || !e.local ||
			e.endpoint != want {
			t.Errorf("checkEngineLink = %+v, %v; want local, at %s", e, err, want)
		}
	})
	t.Run("on macOS and Windows, no connection", func(t *testing.T) {
		podman(t, true, "exit 1", "")
		_, err := checkEngineLink("podman")
		wantLinkError(t, err, partEngine, "podman has no default connection",
			"podman machine init")
	})
	t.Run("on Linux, a mode podman does not report", func(t *testing.T) {
		podman(t, false, "echo 'Cannot connect to Podman' >&2; exit 125", "farm")
		_, err := checkEngineLink("podman")
		wantLinkError(t, err, partEngine, "could not tell where the podman engine is "+
			"(`podman info --format {{.Host.ServiceIsRemote}}` failed: ",
			"check the runtime: podman info --format {{.Host.ServiceIsRemote}}")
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
	// Each resolver opened is named on a line of its own, from the one
	// reading of resolv.conf, for the relay's claim; IPv6 ones are neither.
	if opened := `--dport 53 -j ACCEPT
  echo "` + relayResolverLine + `$ns"
done`; !strings.Contains(s, opened) || strings.Count(s, "resolv.conf") != 1 ||
		!strings.Contains(s, `$2 !~ /:/`) {
		t.Errorf("the script does not name the resolvers it opens:\n%s", s)
	}
	// The namespace is dumped before warden's rules and after them.
	if before, after, ok := strings.Cut(s, relayApplied); !ok ||
		!strings.Contains(before, dumpScript) || strings.Contains(before, "ip6tables -P") ||
		!strings.HasSuffix(after, dumpScript) {
		t.Errorf("the relay namespace's script does not dump the namespace before "+
			"and after its rules:\n%s", s)
	}
}

// The relay's namespace must hold what the sidecar left there, less what was
// there before it but the runtime's resolver: a rule a hook or a plugin put
// there before warden's rules is refused, as one added after them.
func TestRelayReference(t *testing.T) {
	for _, rt := range []string{"docker", "podman"} {
		before := readTestdata(t, "buildlink-dump-"+rt+"-relay-before.txt")
		after := readTestdata(t, "buildlink-dump-"+rt+"-relay.txt")
		if bad := compareDump("the relay's namespace", parseDump(after),
			relayReference(before, after)); bad != "" {
			t.Errorf("%s: %s", rt, bad)
		}
		// A hook let the relay reach everything before warden's rules: the
		// rule stays first in OUTPUT, ahead of warden's REJECTs.
		hook := "table ip filter {\n\tchain OUTPUT {\n\t\ttype filter hook output " +
			"priority filter; policy accept;\n\t\tcounter accept\n\t}\n}\n## ipv6\n"
		hooked := strings.Replace(before, "## ipv6\n", hook, 1)
		filterOutput := "type filter hook output priority filter; policy accept;\n"
		hookedAfter := strings.Replace(after, filterOutput,
			filterOutput+"\t\tcounter accept\n", 1)
		if bad := compareDump("the relay's namespace", parseDump(hookedAfter),
			relayReference(hooked, hookedAfter)); bad != "the relay's namespace has a "+
			"rule warden did not add: nft: counter accept" {
			t.Errorf("%s, a rule before isolation: %q", rt, bad)
		}
	}
	for before, foreign := range map[string]string{
		// docker's resolver in the legacy backend is the runtime's.
		"## iptables-legacy\n*nat\n:OUTPUT ACCEPT [0:0]\n:DOCKER_OUTPUT - [0:0]\n" +
			"-A OUTPUT -d 127.0.0.11/32 -j DOCKER_OUTPUT\n" +
			"-A DOCKER_OUTPUT -d 127.0.0.11/32 -p udp -m udp --dport 53 -j DNAT " +
			"--to-destination 127.0.0.11:58302\n" +
			"-A DOCKER_POSTROUTING -s 127.0.0.11/32 -p udp -m udp --sport 58302 -j SNAT " +
			"--to-source :53\nCOMMIT\n": "",
		// Any other nat rule is not, nor a filter rule naming 127.0.0.11.
		"## iptables-legacy\n*nat\n-A OUTPUT -p tcp -j DNAT --to-destination " +
			"10.0.0.1\nCOMMIT\n": "iptables-legacy: -A OUTPUT -p tcp -j DNAT " +
			"--to-destination 10.0.0.1",
		"## iptables-legacy\n*filter\n-A OUTPUT -d 127.0.0.11/32 -j ACCEPT\nCOMMIT\n": "iptables-legacy: -A OUTPUT -d 127.0.0.11/32 -j ACCEPT",
		"## nft\ntable ip filter {\n\tchain OUTPUT {\n\t\tip daddr 127.0.0.11 accept\n" +
			"\t}\n}\n": "nft: ip daddr 127.0.0.11 accept",
		"## nft\ntable inet hook {\n\tchain out {\n\t\ttype filter hook output " +
			"priority -10; policy accept;\n\t\tip daddr 10.0.0.0/8 accept\n\t}\n}\n" +
			"table ip nat {\n\tchain OUTPUT {\n\t\tip daddr 127.0.0.11 counter jump " +
			"DOCKER_OUTPUT\n\t}\n}\n": "nft: ip daddr 10.0.0.0/8 accept",
	} {
		// The namespace after isolation still holds what was there before.
		after := before + "## nft\ntable ip filter {\n\tchain OUTPUT {\n\t\toifname " +
			"\"lo\" counter accept\n\t}\n}\n"
		bad := compareDump("ns", parseDump(after), relayReference(before, after))
		if want := "ns has a rule warden did not add: " + foreign; (foreign == "" &&
			bad != "") || (foreign != "" && bad != want) {
			t.Errorf("before\n%s\ncompareDump = %q, want %q", before, bad, foreign)
		}
	}
}

// isolateRelay keeps what the relay's namespace must hold, from the dumps
// the sidecar printed before and after its rules, and the resolvers it
// printed between them for the claim, and fails when it printed no such pair.
func TestIsolateRelay(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	_, _ = fakeCLI(t, `"container run") cat '`+out+`' ;;`)
	before := readTestdata(t, "buildlink-dump-docker-relay-before.txt")
	after := readTestdata(t, "buildlink-dump-docker-relay.txt")
	if err := os.WriteFile(out, []byte(before+relayApplied+"\n"+
		relayResolverLine+"127.0.0.11\n"+after), 0o644); err != nil {
		t.Fatal(err)
	}
	b := &build{relayContainer: "warden-relay-k3v9x2ab", netnsImage: "warden-netns"}
	if err := b.isolateRelay(); err != nil {
		t.Fatal(err)
	}
	if bad := compareDump("ns", parseDump(after), b.relayWant); bad != "" {
		t.Errorf("relayWant: %s", bad)
	}
	if got := driver.UpstreamDNS(b.relayDNS); !slices.Equal(got, []string{"127.0.0.11"}) {
		t.Errorf("relayDNS %v, want the resolver the sidecar opened", got)
	}
	if err := os.WriteFile(out, []byte(after), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := b.isolateRelay(); err == nil || !strings.Contains(err.Error(),
		"the sidecar printed no") {
		t.Errorf("isolateRelay = %v, want the missing dump's error", err)
	}
}

func readTestdata(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	// The dumps are Linux tools' output; a Windows checkout may give them
	// CRLF line ends, which the tests' edits of a dump would not match.
	return strings.ReplaceAll(string(b), "\r\n", "\n")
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

// The build network is created with IPv6 off: docker and podman are told
// so whatever their defaults say; finch (nerdctl) has no such flag, and its
// networks have IPv6 only when asked (decision 5).
func TestBuildNetworkCreatedWithoutIPv6(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake runtime is a POSIX shell script")
	}
	for rt, want := range map[string]string{
		"docker": "network create --driver bridge --subnet 100.64.87.8/29 --ipv6=false " +
			"warden-k3v9x2ab",
		"podman": "network create --driver bridge --subnet 100.64.87.8/29 --ipv6=false " +
			"warden-k3v9x2ab",
		"finch": "network create --driver bridge --subnet 100.64.87.8/29 warden-k3v9x2ab",
	} {
		dir := t.TempDir()
		log := filepath.Join(dir, "calls")
		writeScript(t, filepath.Join(dir, rt), "#!/bin/sh\necho \"$*\" >> '"+log+"'\n")
		old := ctrctl.Cli
		ctrctl.Cli = []string{filepath.Join(dir, rt)}
		err := networkCreate("100.64.87.8/29", "warden-k3v9x2ab")
		ctrctl.Cli = old
		if calls, _ := os.ReadFile(log); err != nil || string(calls) != want+"\n" {
			t.Errorf("%s: networkCreate ran %q, %v; want %q", rt, calls, err, want)
		}
	}
}

// A member of the build network other than the build's holder and relay
// refuses the build, naming it, with the fix (decision 8).
func TestCheckNetworkStrayMember(t *testing.T) {
	dir := t.TempDir()
	inspect := filepath.Join(dir, "inspect.json")
	if err := os.WriteFile(inspect, []byte(readTestdata(t,
		"buildlink-network-docker.json")), 0o644); err != nil {
		t.Fatal(err)
	}
	members := filepath.Join(dir, "members")
	_, _ = fakeCLI(t, `"network inspect") cat '`+inspect+`' ;;
"container ls") cat '`+members+`' ;;`)
	b := &build{buildID: "k3v9x2ab", isolatedNetwork: "warden-k3v9x2ab",
		subnet: subnet{CIDR: "100.64.87.8/29"}}
	sound := "warden-holder-k3v9x2ab\nwarden-relay-k3v9x2ab\n"
	if err := os.WriteFile(members, []byte(sound), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := b.checkNetwork(); err != nil {
		t.Errorf("checkNetwork with the holder and the relay = %v, want nil", err)
	}
	if err := os.WriteFile(members, []byte(sound+"warden-stray-k3v9x2ab\n"),
		0o644); err != nil {
		t.Fatal(err)
	}
	var fe *driver.FixableError
	if err := b.checkNetwork(); !errors.As(err, &fe) ||
		fe.Error() != "build link: build network: network warden-k3v9x2ab has member "+
			"warden-stray-k3v9x2ab" ||
		fe.Fix != "remove warden-stray-k3v9x2ab from the network; warden clean "+
			"removes a build's leftovers" {
		t.Errorf("checkNetwork with a stray member = %v, want the build network's "+
			"error naming it", err)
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
