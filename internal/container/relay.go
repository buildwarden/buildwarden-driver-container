package container

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/buildwarden/buildwarden/driver"
	"github.com/buildwarden/buildwarden/driver/relaysource"
	"github.com/buildwarden/buildwarden/relaycfg"
)

// defaultRelaySource is the relay release a build runs when nothing names
// another: one release, moved by an ordinary change here, so that the relay
// a build gets does not depend on the day.
const defaultRelaySource = "https://github.com/buildwarden/buildwarden-relay/releases/" +
	"download/v1.0.0-dev.1/"

// relayEntry is the one entry this driver runs, and its default
// relay_shapes: the relay's Linux binary for the host's architecture, which
// it wraps in an image. A relay of another architecture would run only under
// emulation.
const relayEntry = "binary:linux/native"

// byDefault is where a value nobody set comes from, as relaysource's
// messages put it.
const byDefault = "by the driver's default"

//go:embed images/relay.Containerfile
var relayContainerfile []byte

// relayChoice is the relay a build runs, as its settings name it: an image,
// or a release. The kit's resolver reads the release, so source, shapes and
// check are in its terms.
type relayChoice struct {
	// image is relay_image, or "" for a relay from a release; imageWhere is
	// where it was set, for messages.
	image, imageWhere string
	// source is relay_source or the driver's default, and sourceWhere where
	// it was set, "" for the default.
	source, sourceWhere string
	shapes              relaysource.Preference
	check               relaysource.Check
}

// relaySettings reads the relay the settings set name, and refuses an image
// that is not one and an image named beside a key of a release, whichever
// table, old name or variable set either: a named image comes from no
// release, so the key could not apply to it. The kit has already refused a
// relay_shapes or relay_verify that is not one. Nothing is downloaded.
func relaySettings(set driver.Settings) (relayChoice, error) {
	img, _ := set.String("relay-image")
	if err := checkRelayImage(img, set.Source("relay-image")); err != nil {
		return relayChoice{}, err
	}
	if img != "" {
		where := keyInFile(set.Source("relay-image"))
		return relayChoice{image: img, imageWhere: where}, checkImageAlone(set, where)
	}
	c := relayChoice{source: defaultRelaySource, shapes: relaysource.Preference{
		Entries: []string{relayEntry}, Where: byDefault}}
	if v, ok := set.String("relay-source"); ok {
		c.source, c.sourceWhere = v, set.Source("relay-source")
	}
	var shapes []string
	if ok, err := set.Decode("relay-shapes", &shapes); err != nil {
		return relayChoice{}, err
	} else if ok {
		c.shapes = relaysource.Preference{Entries: shapes,
			Where: "in " + fileOf(set.Source("relay-shapes"))}
	}
	if v, ok := set.String("relay-verify"); ok {
		var err error
		c.check, err = relaysource.ParseCheck(v, "in "+fileOf(set.Source("relay-verify")))
		if err != nil {
			return relayChoice{}, err
		}
	}
	return c, nil
}

// checkImageAlone refuses a relay image, set at imageWhere, beside a key
// that names a release or what is taken or checked of one.
func checkImageAlone(set driver.Settings, imageWhere string) error {
	for _, k := range []struct{ setting, key string }{{"relay-source", "relay_source"},
		{"relay-shapes", "relay_shapes"}, {"relay-verify", "relay_verify"}} {
		// Set at all: "" and none are values too, and the user wrote them.
		if set.Source(k.setting) == "" {
			continue
		}
		return driver.Fixable("remove one of them; to keep "+k.key+" for other drivers, "+
			"set it under their own [driver.<name>] tables",
			"%s and %s are both set: a named relay image is not taken from a release",
			imageWhere, keyInFile(set.Source(k.setting)))
	}
	return nil
}

// named is the relay for a message: the image, or the release's source.
func (c relayChoice) named() string {
	if c.image != "" {
		return c.image
	}
	return c.source
}

// where is what names the relay, for a message.
func (c relayChoice) where() string {
	switch {
	case c.image != "":
		return c.imageWhere
	case c.sourceWhere != "":
		return keyInFile(c.sourceWhere)
	}
	return "the driver's default relay_source"
}

// resolveRelayImage readies the relay's image: the one the settings name, or
// one made of the release's binary. Neither stands in for the other when it
// fails (GLOBAL-10).
func (b *build) resolveRelayImage(ctx context.Context) error {
	if b.d.relay.image != "" {
		return b.namedRelayImage()
	}
	return b.wrappedRelayImage(ctx)
}

// namedRelayImage uses the image relay_image names as the engine has it, and
// pulls it only when the engine has none, as the runtimes' own run does: an
// image built on this machine and never pushed is one a user may name.
func (b *build) namedRelayImage() error {
	b.relayImage = b.d.relay.image
	if b.imageExists(b.relayImage) {
		logInfo(b.req, "Using relay image: "+b.relayImage)
		return nil
	}
	logInfo(b.req, "Pulling relay image: "+b.relayImage)
	if err := b.pullImage(b.relayImage); err != nil {
		return driver.Fixable("check that "+b.d.relay.where()+" names an image the "+
			"container runtime has or can pull", "the relay image: %v", err)
	}
	return nil
}

// wrappedRelayImage gets the relay's binary from its release into this
// build's work directory, checked there as relay_verify asks, and makes an
// image of it, named by its content and kept, as the holder's is: a second
// build with the same relay makes nothing, and another binary, whatever
// source it came from, is another image (DRV-77). The name has the whole
// hash, as the binary may be anyone's: an image kept from a build that
// checked nothing must not answer for a binary that relay_verify passed.
func (b *build) wrappedRelayImage(ctx context.Context) error {
	dir := filepath.Join(b.workDir, "relay-image")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	c := b.d.relay
	where := byDefault
	if c.sourceWhere != "" {
		where = "in " + fileOf(c.sourceWhere)
	}
	r, err := relaysource.Get(ctx, relaysource.Request{Source: c.source, Where: where,
		Shapes: c.shapes, Compatible: []string{relayEntry}, Arch: runtime.GOARCH,
		Check: c.check, Dir: dir, CacheDir: driver.CacheDir(),
		Log: func(line string) { logInfo(b.req, line) }})
	if err != nil {
		return err
	}
	bin, err := os.ReadFile(r.Files[relaysource.RelayBinary].Path)
	if err != nil {
		return err
	}
	b.relayImage = "warden-relay-image:" + contentHash(relayContainerfile, bin)
	if b.imageExists(b.relayImage) {
		return nil
	}
	logInfo(b.req, "Building relay image: "+b.relayImage)
	if err := buildImage(b.relayImage, dir, relayContainerfile, ""); err != nil {
		return fmt.Errorf("error building relay image: %w", err)
	}
	return nil
}

// relayRunArgs starts the relay container, the same way for a named image
// and a wrapped one: the relay's launch arguments, and no privilege it does
// not need. It writes nothing (FORM-37), so its root is read-only, and it
// binds 53, 80 and 443 as an ordinary user with no capability because the
// sysctl opens them in its own namespace, as docker's default does and
// podman's does not. eth0 is what every runtime names a container's one
// interface; a relay that finds none there refuses to be claimed.
func (b *build) relayRunArgs(hostPort int, claimToken string) []string {
	return []string{"container", "run",
		"--detach",
		"--name", relayName(b.buildID),
		"--network", "warden-" + b.buildID,
		"--ip", b.subnet.RelayIP,
		"--publish", fmt.Sprintf("127.0.0.1:%d:%d", hostPort, relaycfg.DefaultPort),
		"--env", relaycfg.TokenEnv + "=" + claimToken,
		"--read-only",
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--sysctl", "net.ipv4.ip_unprivileged_port_start=0",
		b.relayImage,
		"--mode=container",
		fmt.Sprintf("--claim-addr=0.0.0.0:%d", relaycfg.DefaultPort),
		"--build-if=eth0",
	}
}

// relayNotStarted is the error of a relay container the runtime did not
// start. An image whose entry point cannot be run or that has none is for
// whoever named the relay to mend: docker and podman say so by exit codes 126
// and 127, while finch exits 1, as for any failure of its run, so for finch it
// is told by the OCI runtime's words for an exec that failed (isExecFailure).
// Any other failure is the runtime's own.
func (b *build) relayNotStarted(err error, stderr string) error {
	var ee *exec.ExitError
	if errors.As(err, &ee) && (ee.ExitCode() == 126 || ee.ExitCode() == 127 ||
		isExecFailure(stderr)) {
		return driver.Fixable("check that "+b.d.relay.where()+" names a relay for "+
			"this machine, or an image whose entry point is one",
			"the relay (%s) cannot be run: %s", b.d.relay.named(), stderr)
	}
	return fmt.Errorf("error starting relay container: %w: %s", err, stderr)
}

// isExecFailure reports whether a runtime's start error is the OCI runtime's
// failure to exec the container's process, as finch (nerdctl and runc) gives
// it: `failed to create shim task: OCI runtime create failed: ... exec:
// \"--mode=container\": executable file not found in $PATH`, its quotes
// escaped as finch logs them in its msg field. Both parts are needed: an OCI
// runtime failure of a network or a mount has no `exec: "`, and stays the
// runtime's own.
func isExecFailure(stderr string) bool {
	return strings.Contains(stderr, "OCI runtime create failed") &&
		(strings.Contains(stderr, `exec: "`) || strings.Contains(stderr, `exec: \"`))
}

// relayStopped is the error of a relay whose container is no longer running,
// with its exit code and its own last words, which say what the sidecar's
// failure to join its namespace does not; nil when it runs, or when the
// runtime does not say.
func (b *build) relayStopped() error {
	out, err := runCLI("container", "inspect",
		"--format", "{{.State.Running}} {{.State.ExitCode}}", b.relayContainer)
	code, stopped := strings.CutPrefix(out, "false ")
	if err != nil || !stopped {
		return nil
	}
	c := b.d.relay
	return driver.Fixable(
		"check that "+c.where()+" names a relay that takes the launch arguments",
		"the relay (%s) stopped as it started, exit code %s:\n%s", c.named(), code,
		lastLines(containerLogs(b.relayContainer)))
}

// relayResolverLine starts each line the sidecar prints for a resolver whose
// port 53 it opened to the relay.
const relayResolverLine = "==== relay resolver "

// cutResolvers reads the resolvers that start out, what relayNamespaceScript
// prints after relayApplied, and returns them and the dump that follows. The
// claim gives the relay these, so that it asks exactly the servers the
// firewall lets it reach.
func cutResolvers(out string) (resolvers []netip.Addr, dump string, err error) {
	for {
		line, rest, _ := strings.Cut(out, "\n")
		s, ok := strings.CutPrefix(line, relayResolverLine)
		if !ok {
			break
		}
		addr, err := netip.ParseAddr(strings.TrimSpace(s))
		if err != nil || !addr.Is4() {
			return nil, "", fmt.Errorf("the relay's container has the resolver %q in "+
				"/etc/resolv.conf, which is not an IPv4 address", s)
		}
		resolvers, out = append(resolvers, addr), rest
	}
	if len(resolvers) == 0 {
		return nil, "", driver.Fixable("give the container runtime an IPv4 DNS server",
			"the relay's container has no IPv4 resolver in /etc/resolv.conf")
	}
	return resolvers, out, nil
}
