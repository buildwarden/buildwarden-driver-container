package container

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buildwarden/buildwarden-driver-container/internal/container/guestfiles"
	"github.com/buildwarden/buildwarden/driver"
	"github.com/buildwarden/buildwarden/driver/drivercmd"
)

// standInWardenIO is the guest file TestMain gives every test: a test build
// embeds none, and a driver without it refuses every build.
var standInWardenIO = []byte("the embedded warden-io")

// junkBesideTheDriver puts a warden-io beside the running test binary, where
// a stamped driver once looked for it.
func junkBesideTheDriver(t *testing.T) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(filepath.Dir(exe), "warden-io")
	if err := os.WriteFile(p, []byte("junk"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(p) })
}

// stampedVersion makes the driver a release's until the test ends.
func stampedVersion(t *testing.T) {
	t.Helper()
	old := Version
	Version = "1.0.0"
	t.Cleanup(func() { Version = old })
}

// A build that names no image is refused before the runtime is asked for one.
func TestNoImage(t *testing.T) {
	b := &build{d: &runner{runtime: "docker"}, buildID: "k3v9x2ab",
		req: &driver.BuildRequest{Quiet: true, TempDir: t.TempDir()}}
	_, err := b.setup(t.Context())
	wantFixable(t, err, "the build names no image to run in", "name one the container "+
		"runtime can pull: with --image beside --script, or as the Containerfile's FROM")
}

// A driver built without its guest files, as this test binary is, refuses a
// build, its probe and doctor, stamped or not and whatever lies beside it,
// before the runtime is asked anything and before a file is made. What uses
// none of them works.
func TestNoGuestFiles(t *testing.T) {
	log := dockerOnPath(t, runtimeWithBuilds)
	junkBesideTheDriver(t)
	stampedVersion(t)
	old := guestFiles
	guestFiles = guestfiles.WardenIO
	t.Cleanup(func() { guestFiles = old })
	start := &driver.Start{Contract: 1, BuildID: "k3v9x2ab", Mode: driver.ModeBuild,
		GuestOS: "linux", BaseImage: "alpine", TempDir: filepath.Join(t.TempDir(), "tmp"),
		StateFile: filepath.Join(t.TempDir(), "x.state")}
	_, runErr := onRuntime("docker").run(t.Context(), start, nil)
	_, doctorErr := onRuntime("docker").doctor(t.Context(), &drivercmd.DoctorRequest{})
	for name, err := range map[string]error{"the probe": onRuntime("docker").preflight(t.Context(), start),
		"run": runErr, "doctor": doctorErr} {
		var fe *driver.FixableError
		if !errors.As(err, &fe) ||
			fe.Msg != "this container driver was built without its guest files" ||
			fe.Fix != "build it with 'make build' in buildwarden-driver-container, "+
				"which embeds them" {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, p := range []string{log, start.TempDir, start.StateFile} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a refusal asked the runtime or made a file: %s (%v)", p, err)
		}
	}

	if _, err := Driver("docker").Description(); err != nil {
		t.Errorf("describe: %v", err)
	}
	for _, command := range []string{drivercmd.CmdReap, drivercmd.CmdClean} {
		req := &drivercmd.Request{Contract: 1, TempDir: t.TempDir()}
		if command == drivercmd.CmdReap {
			req.BuildID = "k3v9x2ab"
		}
		res, out, err := callContainer(t, "docker", command, req)
		if err != nil || res.Removed == 0 {
			t.Errorf("%s = %+v, %v:\n%s", command, res, err, out)
		}
	}
}

// A driver alone in a directory, with its helper images named as a release
// names them, readies a build with no Go toolchain and no source tree, and
// the build container gets the warden-io it embeds, not one beside it.
func TestOneFile(t *testing.T) {
	_, log := fakeCLI(t, `"image inspect") ;;
"container cp") cat > "$(dirname "$0")/copied" ;;`)
	junkBesideTheDriver(t)
	stampedVersion(t)
	executableAt(t, filepath.Join(tree(t, nil), "warden-driver-docker"))
	oldHolder, oldNetns := holderImageRef, netnsImageRef
	holderImageRef, netnsImageRef = "holder@sha256:aa", "netns@sha256:bb"
	t.Cleanup(func() { holderImageRef, netnsImageRef = oldHolder, oldNetns })

	b := &build{d: &runner{runtime: "docker"}, workDir: t.TempDir(),
		buildContainer: "warden-build-k3v9x2ab"}
	for _, step := range []func() error{b.stageExecutor, b.resolveSupportImages,
		b.copyExecutor} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	if b.holderImage != holderImageRef || b.netnsImage != netnsImageRef {
		t.Errorf("helper images %q and %q", b.holderImage, b.netnsImage)
	}
	if calls := callsOf(log); strings.Contains(calls, "image build") {
		t.Errorf("a helper image was built:\n%s", calls)
	}
	copied, err := os.ReadFile(filepath.Join(filepath.Dir(log), "copied"))
	if err != nil {
		t.Fatal(err)
	}
	files := tar.NewReader(bytes.NewReader(copied))
	for {
		h, err := files.Next()
		if err != nil {
			t.Fatalf("no /.warden/warden-io was copied: %v", err)
		}
		if h.Name != ".warden/warden-io" {
			continue
		}
		got, err := io.ReadAll(files)
		if err != nil || !bytes.Equal(got, standInWardenIO) || h.Mode != 0o755 {
			t.Errorf("copied %q, mode %o, %v; want %q", got, h.Mode, err, standInWardenIO)
		}
		return
	}
}

// A development build outside its source tree cannot make the holder, and
// says so before it readies the relay: nothing is asked of the runtime, and
// nothing downloaded.
func TestDevBuildAloneFailsFirst(t *testing.T) {
	_, log := fakeCLI(t, `*) ;;`)
	executableAt(t, filepath.Join(tree(t, nil), "warden-driver-docker"))
	b := &build{buildID: "k3v9x2ab",
		d:   &runner{runtime: "docker", relay: relayChoice{image: "relay"}},
		req: &driver.BuildRequest{BaseImage: "alpine", TempDir: t.TempDir()}}
	t.Cleanup(func() { _ = os.RemoveAll(b.workDir) })
	_, err := b.setup(context.Background())
	if err == nil {
		t.Fatal("setup passed, want the holder's error")
	}
	// What warden prints is what the kit sends, which is only the
	// FixableError's own message and fix: it must name what was being made,
	// as the guide gives it, and keep the fix.
	sent := drivercmd.ErrorObject(err)
	if sent.Code != drivercmd.CodeFixable || !strings.HasPrefix(sent.Msg,
		"holder image: building ./cmd/warden-pause from source: ") ||
		!strings.HasSuffix(sent.Msg, " is not inside a buildwarden-driver-container source tree") ||
		!strings.HasPrefix(sent.Fix, "run 'make build' in the container driver's source tree") {
		t.Errorf("sent %+v for %v, want the holder's fixable error", sent, err)
	}
	if _, err := os.Stat(log); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the runtime was asked: %s", callsOf(log))
	}
}
