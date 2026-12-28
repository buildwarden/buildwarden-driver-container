package container

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/buildwarden/buildwarden/driver"
	"github.com/lesiw/ctrctl"
)

// The holder and the iptables sidecar are trusted code: the holder runs before
// the build's network is isolated, and the sidecar runs --privileged. A release
// build sets these (make build's HOLDER_IMAGE and NETNS_IMAGE) to the images it
// publishes, by digest
// (ghcr.io/buildwarden/holder@sha256:...), and the driver runs exactly those. When
// unset (a development build), the driver builds them from the embedded
// Containerfiles and tags them by content hash, never by a reusable tag.
var (
	holderImageRef string
	netnsImageRef  string
)

//go:embed images/holder.Containerfile
var holderContainerfile []byte

//go:embed images/netns.Containerfile
var netnsContainerfile []byte

// resolveSupportImages sets the holder and sidecar images for this build.
func (b *build) resolveSupportImages() error {
	var err error
	if b.holderImage, err = b.supportImage(holderImageRef, b.buildHolderImage); err != nil {
		return inContext("holder image", err)
	}
	if b.netnsImage, err = b.supportImage(netnsImageRef, b.buildNetnsImage); err != nil {
		return inContext("network isolation image", err)
	}
	return nil
}

// inContext prefixes err with what was being made. warden is sent only a
// FixableError's own message and fix (the kit's drivercmd.ErrorObject), so
// one wrapped with %w would reach the user without the words that say what
// failed. A FixableError inside err therefore comes back as one whose own
// message is the whole chain, with its fix kept.
func inContext(what string, err error) error {
	var fixable *driver.FixableError
	if errors.As(err, &fixable) {
		return &driver.FixableError{Msg: what + ": " + err.Error(), Fix: fixable.Fix}
	}
	return fmt.Errorf("%s: %w", what, err)
}

func (b *build) supportImage(ref string, build func() (string, error)) (string, error) {
	if ref == "" {
		return build()
	}
	if b.imageExists(ref) {
		return ref, nil
	}
	args := append(ctrctl.Cli, "pull", ref)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("pulling %s: %w", ref, err)
	}
	return ref, nil
}

// imageExists reports whether the runtime has the image ref. finch's `image
// inspect` finds no image by <name>@<digest>, though its run does (seen with
// finch 1.19.0, nerdctl 2.2.2), so finch is asked again by the digest alone. An
// image can be there under another name only, which is not ref: its RepoDigests
// must hold ref itself. Without this, a released driver on finch would pull its
// helper images in every build, and need the registry each time.
func (b *build) imageExists(ref string) bool {
	if _, err := runCLI("image", "inspect", ref); err == nil {
		return true
	}
	_, digest, byDigest := strings.Cut(ref, "@")
	if !byDigest || b.d.runtime != "finch" {
		return false
	}
	out, err := runCLI("image", "inspect", "--format", "{{json .RepoDigests}}", digest)
	if err != nil {
		return false
	}
	var refs []string
	return json.Unmarshal([]byte(out), &refs) == nil && slices.Contains(refs, ref)
}

// buildHolderImage cross-compiles cmd/warden-pause and builds the holder image
// from it, tagged by the hash of the Containerfile and the binary.
func (b *build) buildHolderImage() (string, error) {
	dir := filepath.Join(b.workDir, "holder-image")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	bin := filepath.Join(dir, "warden-pause-"+runtime.GOARCH)
	if err := goBuildLinux(holderPackage, bin); err != nil {
		return "", err
	}
	data, err := os.ReadFile(bin)
	if err != nil {
		return "", err
	}
	tag := "warden-holder:" + contentHash(holderContainerfile, data)[:16]
	return tag, b.buildSupportImage(tag, dir, holderContainerfile,
		"TARGETARCH="+runtime.GOARCH)
}

func (b *build) buildNetnsImage() (string, error) {
	dir := filepath.Join(b.workDir, "netns-image")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tag := "warden-netns:" + contentHash(netnsContainerfile)[:16]
	return tag, b.buildSupportImage(tag, dir, netnsContainerfile, "")
}

func (b *build) buildSupportImage(tag, dir string, containerfile []byte, buildArg string) error {
	if b.imageExists(tag) {
		return nil
	}
	return buildImage(tag, dir, containerfile, buildArg)
}

// buildImage builds the image tag from containerfile, with dir as its
// context.
func buildImage(tag, dir string, containerfile []byte, buildArg string) error {
	file := filepath.Join(dir, "Containerfile")
	if err := os.WriteFile(file, containerfile, 0o644); err != nil {
		return err
	}
	opts := &ctrctl.ImageBuildOpts{Tag: tag, File: file, BuildArg: buildArg}
	_, err := ctrctl.ImageBuild(opts, dir, "")
	return err
}

// contentHash is the whole SHA-256 of parts, in hex, which an image tag has
// room for (64 of its 128 characters). A tag may keep less of it only when
// the parts are the driver's own: for content from elsewhere, two that share
// a short prefix can be made on purpose, and one would run as the other.
func contentHash(parts ...[]byte) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write(p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// goBuildLinux cross-compiles a package of this module for Linux on the
// host's architecture (development builds), in the driver's source tree.
func goBuildLinux(pkg, out string) error {
	root, err := sourceRoot()
	if err != nil {
		return fmt.Errorf("building %s from source: %w", pkg, err)
	}
	cmd := exec.Command("go", "build", "-o", out, pkg)
	cmd.Env = append(os.Environ(), "GOOS=linux", "CGO_ENABLED=0")
	cmd.Dir = root
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("cross-compiling %s: %w", pkg, err)
	}
	return nil
}
