package container

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/buildwarden/buildwarden/driver"
	"github.com/buildwarden/buildwarden/driver/relaysource"
)

// fakeRelay writes a file with a Linux executable's header for the
// architecture arch and body after it, all a resolver reads of a relay.
func fakeRelay(t *testing.T, arch, body string) string {
	t.Helper()
	h := make([]byte, 64)
	copy(h, "\x7fELF\x02\x01\x01")
	binary.LittleEndian.PutUint16(h[16:], 2) // an executable
	machine := map[string]uint16{"amd64": 62, "arm64": 183}[arch]
	binary.LittleEndian.PutUint16(h[18:], machine)
	binary.LittleEndian.PutUint32(h[20:], 1)
	binary.LittleEndian.PutUint16(h[52:], 64) // the header's own size
	path := filepath.Join(t.TempDir(), "relay")
	if err := os.WriteFile(path, []byte(string(h)+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// relayBuild is a build that runs the relay c, with its messages in out.
func relayBuild(t *testing.T, c relayChoice) (b *build, out *bytes.Buffer) {
	t.Helper()
	out = &bytes.Buffer{}
	return &build{d: &runner{relay: c}, buildID: "k3v9x2ab", workDir: t.TempDir(),
		req: &driver.BuildRequest{Stderr: out}}, out
}

func fromSource(source string) relayChoice {
	return relayChoice{source: source, sourceWhere: "/w.toml [driver] relay_source",
		shapes: relaysource.Preference{Entries: []string{relayEntry}, Where: byDefault}}
}

// callsOf is what the fake runtime was asked.
func callsOf(log string) string {
	data, _ := os.ReadFile(log)
	return string(data)
}

// The relay's binary is wrapped in an image named by its content: built from
// a context that holds the binary, under the name the Containerfile copies,
// and the Containerfile alone; not built again while the engine has it; and
// named otherwise for another binary, so that none is run in its place
// (DRV-77). The name has every digit of the SHA-256: two binaries that share
// a shorter prefix can be made on purpose, and the engine would then run the
// one it kept, unchecked, for the one relay_verify passed.
func TestWrappedRelayImage(t *testing.T) {
	// The fake lists the build's context and remembers the tag it built.
	_, log := fakeCLI(t, `"image inspect") test -e "$(dirname "$0")/$3" || exit 1 ;;
"image build") for last; do :; done; ls "$last" > "$(dirname "$0")/context"
	: > "$(dirname "$0")/$(echo "$*" | sed 's/.*\(warden-relay-image:[0-9a-f]*\).*/\1/')" ;;`)
	tags := map[string]string{}
	for _, body := range []string{"one", "two"} {
		source := fakeRelay(t, runtime.GOARCH, body)
		b, out := relayBuild(t, fromSource(source))
		if err := b.resolveRelayImage(t.Context()); err != nil {
			t.Fatal(err)
		}
		bin, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(append(bytes.Clone(relayContainerfile), bin...))
		if b.relayImage != "warden-relay-image:"+hex.EncodeToString(sum[:]) ||
			out.String() != "[warden] Building relay image: "+b.relayImage+"\n" {
			t.Errorf("image %q, said %q", b.relayImage, out)
		}
		tags[b.relayImage] = body
		again, out := relayBuild(t, fromSource(source))
		if err := again.resolveRelayImage(t.Context()); err != nil {
			t.Fatal(err)
		}
		if again.relayImage != b.relayImage || out.Len() != 0 {
			t.Errorf("a second build has %q, not %q, and said %q", again.relayImage,
				b.relayImage, out)
		}
	}
	if len(tags) != 2 {
		t.Errorf("two binaries have the images %v", tags)
	}
	if n := strings.Count(callsOf(log), "image build"); n != 2 {
		t.Errorf("%d images were built, want 2:\n%s", n, callsOf(log))
	}
	if got := callsOf(filepath.Join(filepath.Dir(log), "context")); got !=
		"Containerfile\nrelay-binary\n" {
		t.Errorf("the build context holds %q", got)
	}
}

// The wrapped image holds the binary alone, read-only, run by an ordinary
// user as the entry point (Decision 4).
func TestRelayContainerfile(t *testing.T) {
	var steps []string
	for _, l := range strings.Split(strings.ReplaceAll(string(relayContainerfile), "\r", ""),
		"\n") {
		if l != "" && !strings.HasPrefix(l, "#") {
			steps = append(steps, l)
		}
	}
	want := []string{"FROM scratch", "COPY --chmod=0555 relay-binary /relay",
		"USER 65532:65532", `ENTRYPOINT ["/relay"]`}
	if !slices.Equal(steps, want) {
		t.Errorf("the relay's Containerfile is %q", steps)
	}
}

// A source that cannot be used is the build's error, naming it, and no
// other relay is tried: nothing is asked of the runtime (GLOBAL-10). That
// holds for a binary of another architecture and for a failed check too.
func TestWrappedRelayRefused(t *testing.T) {
	_, log := fakeCLI(t, `*) exit 0 ;;`)
	other := map[string]string{"amd64": "arm64", "arm64": "amd64"}[runtime.GOARCH]
	checked := fromSource(fakeRelay(t, runtime.GOARCH, ""))
	checked.check = relaysource.Check{Kind: relaysource.CheckSHA256,
		Digest: strings.Repeat("0", 64), Asked: "relay_verify = sha256:00 in /w.toml"}
	for want, c := range map[string]relayChoice{
		"cannot read the relay release /no/such/relay (relay_source in /w.toml)": fromSource(
			"/no/such/relay"),
		"no entry of relay_shapes [binary:linux/native] by the driver's default": fromSource(
			fakeRelay(t, other, "")),
		"that relay_verify = sha256:00 in /w.toml expects": checked,
	} {
		b, _ := relayBuild(t, c)
		if err := b.resolveRelayImage(t.Context()); err == nil ||
			!strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
	if calls := callsOf(log); calls != "" {
		t.Errorf("the runtime was asked:\n%s", calls)
	}
}

// A named image the engine has is used as it is, one it has not is pulled,
// and one that cannot be pulled fails the build: no release and no other
// image is tried in its place (GLOBAL-10).
func TestNamedRelayImage(t *testing.T) {
	const image = "registry.example/relay:v1"
	for _, tc := range []struct{ name, runtime, calls, says, err string }{
		{"present", `*) exit 0 ;;`, "image inspect " + image + "\n",
			"[warden] Using relay image: " + image + "\n", ""},
		{"missing", `"image inspect") exit 1 ;;`,
			"image inspect " + image + "\npull " + image + "\n",
			"[warden] Pulling relay image: " + image + "\n", ""},
		{"unpullable", `*) exit 1 ;;`, "image inspect " + image + "\npull " + image + "\n",
			"[warden] Pulling relay image: " + image + "\n", "the relay image: error " +
				"pulling image " + image + ": exit status 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, log := fakeCLI(t, tc.runtime)
			b, out := relayBuild(t, relayChoice{image: image, imageWhere: "WARDEN_RELAY_IMAGE"})
			err := b.resolveRelayImage(context.Background())
			if tc.err != "" {
				wantFixable(t, err, tc.err, "check that WARDEN_RELAY_IMAGE names an image "+
					"the container runtime has or can pull")
			} else if err != nil {
				t.Errorf("got %v, want none", err)
			}
			if b.relayImage != image || callsOf(log) != tc.calls || out.String() != tc.says {
				t.Errorf("image %q, asked %q, said %q", b.relayImage, callsOf(log), out)
			}
		})
	}
}

// The relay container is started the same way for a wrapped image and a
// named one: with no privilege it does not need, and its launch arguments
// after the image's name, where they reach its entry point (FORM-36,
// FORM-37).
func TestRelayContainerStart(t *testing.T) {
	for _, image := range []string{"warden-relay-image:0123456789abcdef",
		"registry.example/relay:v1"} {
		_, log := fakeCLI(t, `"container run") echo the-relay ;;`)
		b := &build{buildID: "k3v9x2ab", relayImage: image,
			subnet: subnet{RelayIP: "100.64.87.2"}}
		addr, err := b.startRelayContainer("the-token")
		if err != nil {
			t.Fatal(err)
		}
		port := strings.TrimPrefix(addr, "127.0.0.1:")
		want := "container run --detach --name warden-relay-k3v9x2ab --network " +
			"warden-k3v9x2ab --ip 100.64.87.2 --publish 127.0.0.1:" + port + ":8301 " +
			"--env WARDEN_CLAIM_TOKEN=the-token --read-only --cap-drop ALL --security-opt " +
			"no-new-privileges --sysctl net.ipv4.ip_unprivileged_port_start=0 " + image +
			" --mode=container --claim-addr=0.0.0.0:8301 --build-if=eth0\n"
		if got := callsOf(log); got != want {
			t.Errorf("the runtime was asked\n%s\nwant\n%s", got, want)
		}
	}
}

// A relay container the runtime creates and cannot start, as with an image
// that has nothing to run, is removed: teardown knows only started ones. The
// error names the setting to check.
func TestRelayNotStarted(t *testing.T) {
	_, log := fakeCLI(t, `"container run") echo 'exec: not found' >&2; exit 127 ;;`)
	b := &build{d: &runner{relay: relayChoice{image: "alpine", imageWhere: "WARDEN_RELAY_IMAGE"}},
		buildID: "k3v9x2ab", relayImage: "alpine"}
	_, err := b.startRelayContainer("t")
	wantFixable(t, err, "the relay (alpine) cannot be run: exec: not found",
		"check that WARDEN_RELAY_IMAGE names a relay for this machine, or an image whose "+
			"entry point is one")
	if calls := callsOf(log); strings.Count(calls, "container run") != 1 ||
		!strings.Contains(calls, "container rm --force warden-relay-k3v9x2ab") {
		t.Errorf("the runtime was asked:\n%s", calls)
	}
}

// finch exits 1 for an image with no entry point, and the OCI runtime's words
// say what docker's and podman's 126 and 127 do: the stderr below is finch
// v1.19.0's own, for alpine:3.20 named as the relay. Another failure that
// exits 1, here an OCI runtime failure of a mount, which has no exec, is
// still the runtime's own error, not one for the relay's setting.
func TestRelayNotStartedExitOne(t *testing.T) {
	const finch = `time="2026-12-24T11:59:56-08:00" level=fatal msg="failed to create shim task: ` +
		`OCI runtime create failed: runc create failed: unable to start container process: ` +
		`error during container init: exec: \"--mode=container\": executable file not found in $PATH"`
	const mount = `time="2026-12-24T11:59:56-08:00" level=fatal msg="failed to create shim task: ` +
		`OCI runtime create failed: runc create failed: unable to start container process: ` +
		`error during container init: error mounting \"proc\" to rootfs at \"/proc\": permission denied"`
	for _, tc := range []struct {
		name, stderr string
		fixable      bool
	}{{"exec", finch, true}, {"mount", mount, false}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			f := filepath.Join(dir, "stderr")
			if err := os.WriteFile(f, []byte(tc.stderr+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			fakeCLI(t, `"container run") cat '`+f+`' >&2; exit 1 ;;`)
			b := &build{d: &runner{relay: relayChoice{image: "alpine:3.20",
				imageWhere: "WARDEN_RELAY_IMAGE"}},
				buildID: "k3v9x2ab", relayImage: "alpine:3.20"}
			_, err := b.startRelayContainer("t")
			if tc.fixable {
				wantFixable(t, err, "the relay (alpine:3.20) cannot be run: "+tc.stderr,
					"check that WARDEN_RELAY_IMAGE names a relay for this machine, or an image whose "+
						"entry point is one")
				return
			}
			var fe *driver.FixableError
			if errors.As(err, &fe) || err == nil ||
				!strings.HasPrefix(err.Error(), "error starting relay container: exit status 1: ") {
				t.Errorf("got %v, want the runtime's own error", err)
			}
		})
	}
}

// The resolvers the claim gives the relay are those the sidecar says it
// opened, in order, and the dump after them is what the check compares with;
// with none there, or one the claim could not carry, the build stops.
func TestCutResolvers(t *testing.T) {
	const dump = "## iptables-legacy\n*filter\n"
	line := func(s string) string { return relayResolverLine + s + "\n" }
	for _, tc := range []struct{ name, out, want, err string }{
		{"one", line("127.0.0.11") + dump, "127.0.0.11", ""},
		{"several", line("10.0.0.53") + line("1.1.1.1") + dump, "10.0.0.53 1.1.1.1", ""},
		// IPv6 servers get no line from the script (TestRelayNamespaceScript), so
		// a container with IPv6 ones only is one with none.
		{"none", dump, "", "no IPv4 resolver in /etc/resolv.conf"},
		{"not an address", line("resolver.example") + dump, "", "not an IPv4 address"},
		{"IPv6", line("fd00::53") + dump, "", "not an IPv4 address"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, rest, err := cutResolvers(tc.out)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("got %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || strings.Join(driver.UpstreamDNS(got), " ") != tc.want ||
				rest != dump {
				t.Errorf("got %v, %q, %v", got, rest, err)
			}
		})
	}
	_, _, err := cutResolvers(dump)
	wantFixable(t, err, "the relay's container has no IPv4 resolver in /etc/resolv.conf",
		"give the container runtime an IPv4 DNS server")
}

// A relay whose container has stopped is reported with its exit code and its
// own last lines, naming what to check, and not by the sidecar, which is not
// started; one that stops while the sidecar runs is reported the same way.
func TestRelayStopped(t *testing.T) {
	const logs = "\n\"logs the-relay\") echo 'relay: --mode=container is not known' >&2 ;;"
	stopped := `"container inspect") echo 'false 2' ;;` + logs
	during := `"container inspect") if test -e "$(dirname "$0")/ran"; then echo 'false 2'
	else echo 'true 0'; fi ;;
"container run") : > "$(dirname "$0")/ran"; exit 125 ;;` + logs
	for name, tc := range map[string]struct {
		runtime  string
		sidecars int
	}{"before the sidecar": {stopped, 0}, "during it": {during, 1}} {
		for _, c := range []struct {
			relay       relayChoice
			what, check string
		}{
			{relayChoice{image: "alpine", imageWhere: "WARDEN_RELAY_IMAGE"}, "alpine",
				"WARDEN_RELAY_IMAGE"},
			{fromSource("/srv/relay"), "/srv/relay", "[driver] relay_source in /w.toml"},
			{relayChoice{source: defaultRelaySource}, defaultRelaySource,
				"the driver's default relay_source"},
		} {
			t.Run(name+" "+c.check, func(t *testing.T) {
				_, log := fakeCLI(t, tc.runtime)
				b := &build{d: &runner{relay: c.relay}, relayContainer: "the-relay",
					req: &driver.BuildRequest{Stderr: io.Discard}}
				wantFixable(t, b.isolateRelay(), "the relay ("+c.what+") stopped as it "+
					"started, exit code 2:\nrelay: --mode=container is not known",
					"check that "+c.check+" names a relay that takes the launch arguments")
				if n := strings.Count(callsOf(log), "container run"); n != tc.sidecars {
					t.Errorf("the sidecar ran %d times, want %d", n, tc.sidecars)
				}
			})
		}
	}
}
