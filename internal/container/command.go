package container

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"time"

	"github.com/lesiw/ctrctl"

	"github.com/buildwarden/buildwarden/driver"
	"github.com/buildwarden/buildwarden/driver/drivercmd"
)

// BugURL is where the driver's defects are reported.
const BugURL = "https://github.com/buildwarden/buildwarden-driver-container/issues/new"

// requirements is the page that says how to get a driver's runtime: the guide, at
// the tag of a released version, so that it says what that driver needs whatever
// later ones do, and on main for a dev build.
func requirements(version string) string {
	ref := "main"
	if version != devVersion {
		ref = "v" + version
	}
	return "https://github.com/buildwarden/buildwarden-driver-container/blob/" + ref +
		"/docs/guide.md#requirements"
}

// describeOn is what describe states of the driver name built for the
// architecture goarch, whichever this one is: a container guest of that
// architecture, and the runtime it needs. Nothing else that describe says depends
// on the platform.
func describeOn(name, goarch string) drivercmd.Describe {
	return drivercmd.Describe{Name: name, Version: Version,
		Vendor: "buildwarden", BugURL: BugURL,
		Guests: []string{"container:linux/" + goarch},
		External: &drivercmd.External{Executables: []string{name},
			Instructions: requirements(Version)}}
}

// Statement is what describe states of the driver name built for the platform
// goos and goarch, the members a registry's entry takes from it. A release needs
// it for a file its machine cannot run (tools/statement).
func Statement(name, goos, goarch string) (*drivercmd.Statement, error) {
	ds := describeOn(name, goarch)
	return ds.Statement(goos + "/" + goarch)
}

// Driver is the driver name, one of Names, as the kit runs it
// (specs/driver-contract/v1.md): cmd/warden-driver-container's main gives it to
// drivercmd.MainOf.
func Driver(name string) *drivercmd.Driver {
	rt := onRuntime(name)
	ds := describeOn(name, runtime.GOARCH)
	ds.Capabilities = drivercmd.Capabilities{Shell: true, Keep: "none",
		Exited:         true,
		ReservedRanges: []string{driver.ContainerBaseCIDR},
		RelayShapes:    []string{relayEntry}}
	ds.Settings = settings(name)
	return &drivercmd.Driver{
		Describe:  ds,
		Preflight: rt.preflight,
		Run:       rt.run,
		Reap:      rt.reap,
		Doctor:    rt.doctor,
		Clean:     rt.clean,
		Attach:    rt.attach,
	}
}

// onRuntime is a driver's commands on its container runtime, which is its name.
// reap and attach need no more than the build's ID and that name, so the driver
// writes no state file (DRV-61).
type onRuntime string

// preflight is the probe of run: it refuses a driver without its guest files,
// relay settings that cannot be used, and a runtime that is not installed or
// whose engine is not on this machine (the build link's engine), before anything
// is created. The engine is not asked here; the build's first engine call is
// (checkEngine).
func (rt onRuntime) preflight(_ context.Context, start *driver.Start) error {
	if _, err := rt.runner(start.Settings); err != nil {
		return err
	}
	if err := checkInstalled(string(rt)); err != nil {
		return err
	}
	_, err := checkEngineLink(string(rt))
	return err
}

// runner checks that the driver has its guest files, without which it builds
// nothing, and set's relay settings.
func (rt onRuntime) runner(set driver.Settings) (*runner, error) {
	if _, err := guestFiles(); err != nil {
		return nil, err
	}
	relay, err := relaySettings(set)
	if err != nil {
		return nil, err
	}
	return &runner{runtime: string(rt), relay: relay}, nil
}

// run is the build: the runtime's engine refused unless it is on this machine
// (checkEngineLink), then asked, or finch's stopped VM started, the build's first
// engine call (checkEngine).
func (rt onRuntime) run(ctx context.Context, start *driver.Start,
	host driver.Host) ([]string, error) {
	d, err := rt.runner(start.Settings)
	if err != nil {
		return nil, err
	}
	if _, err := checkEngineLink(d.runtime); err != nil {
		return nil, err
	}
	if err := checkEngine(ctx, d.runtime, start.Settings); err != nil {
		return nil, err
	}
	req := &driver.BuildRequest{ContextDir: start.ContextDir,
		GuestOS: start.GuestOS, BuildScript: start.BuildScript,
		BaseImage: start.BaseImage, TempDir: start.TempDir}
	return d.Run(ctx, req, start, host)
}

// checkEngine is the build's first engine call on the runtime rt: its check,
// within engineTimeout. For docker, podman and Linux finch that is the version
// query; for finch with a VM it is checkFinchVM. One that fails is an error that
// says how to start the runtime, and no other runtime is taken in its place. The
// output directory warden made is left after an error, as after any failed build.
func checkEngine(ctx context.Context, rt string, set driver.Settings) error {
	if checksVMStatus(rt) {
		return checkFinchVM(ctx, set)
	}
	if runtimeAnswers(rt, engineTimeout) {
		return nil
	}
	return notRunning(rt, orAnother+doctorChecks(rt))
}

// checkFinchVM asks finch its VM's state, within engineTimeout, and starts a
// stopped VM when start_vm is true. A stopped VM with the setting false, and a VM
// that does not exist or whose state is not known, are never started: the build
// fails with finchVMError.
func checkFinchVM(ctx context.Context, set driver.Settings) error {
	vm := finchVMState(engineTimeout)
	where := ""
	switch vm.state {
	case vmRunning:
		return nil
	case vmStopped:
		start, from := startFinchVM(set)
		if start {
			return startFinchVMNow(ctx, buildStderr, from)
		}
		where = from
	}
	return finchVMError(vm, where, orAnother+doctorChecks("finch"))
}

// buildStderr is the driver's standard error in run, which warden shows;
// tests capture it.
var buildStderr io.Writer = os.Stderr

// startFinchVMNow starts finch's stopped VM: it says so on w, naming the
// setting and where its value came from, runs `finch vm start` with its
// output on w, and asks the state again. The start has no time limit of its
// own but the build's context (Decision 8, a6): finch returns when lima
// reports the VM up or gives up waiting, and a limit of ours that killed
// it would leave the VM starting behind an error that says it is not. The
// VM is left running after the build, as a start by hand leaves it.
func startFinchVMNow(ctx context.Context, w io.Writer, where string) error {
	fmt.Fprintf(w, "[warden] finch's VM is stopped; starting it (finch vm start), "+
		"as [driver.finch] start_vm is true (%s)\n", where)
	cmd := exec.CommandContext(ctx, "finch", "vm", "start")
	cmd.Stdout, cmd.Stderr = w, w
	// As in runtimeAnswers: limactl can outlive finch and hold the output.
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return finchVMDidNotStart(" " + err.Error())
	}
	if vm := finchVMState(engineTimeout); vm.state != vmRunning {
		return finchVMDidNotStart(", then `finch vm status`: " + vmStateWord(vm))
	}
	return nil
}

// reap removes what build req.BuildID left: its containers, network and work
// directories. A runtime that does not answer is an
// error, never nothing to remove (DRV-24); finch's VM is not started.
func (rt onRuntime) reap(_ context.Context, req *drivercmd.ReapRequest) (int, error) {
	useRuntime(string(rt))
	w := stderrOf(req.Streams)
	removed, err := removeResources(w, func(id string) bool {
		return id == req.BuildID
	})
	if err != nil {
		return removed, notRunning(string(rt), "")
	}
	n, err := removeWorkDirs(w, req.TempDir, func(id string) bool {
		return id == req.BuildID
	})
	return removed + n, err
}

// doctor checks what a build checks before it creates anything: the driver's
// own guest files, the relay's settings, with nothing downloaded, and the
// runtime, which it names (DRV-25), and whose health check it is
// (doctorRuntime). It never starts finch's VM: a
// stopped one that a build would start (start_vm true) is reported
// on a line under the runtime's, and does not block. Then
// the build link: an engine not on this machine blocks it; otherwise each
// part has its line (doctorLinkLines). warden prints ok after it when
// nothing blocks.
func (rt onRuntime) doctor(_ context.Context, req *drivercmd.DoctorRequest) (bool, error) {
	if _, err := rt.runner(req.Settings); err != nil {
		return false, err
	}
	note, err := doctorRuntime(string(rt), req.Settings)
	if err != nil {
		return false, err
	}
	e, err := checkEngineLink(string(rt))
	if err != nil {
		return false, err
	}
	out := stdoutOf(req.Streams)
	fmt.Fprintf(out, "container runtime: %s\n", rt)
	if note != "" {
		fmt.Fprintln(out, note)
	}
	doctorLinkLines(out, e)
	return false, nil
}

// clean removes, on the driver's runtime alone, the containers and networks of
// every build that is neither in keep_ids nor waited on by a live driver's waiter
// (DRV-27). It never starts finch's VM.
func (rt onRuntime) clean(_ context.Context, req *drivercmd.CleanRequest) (int, error) {
	useRuntime(string(rt))
	live := liveProcessBuilds()
	if live == nil {
		live = map[string]bool{}
	}
	for _, id := range req.KeepIDs {
		live[id] = true
	}
	dead := func(id string) bool { return !live[id] }
	removed, err := removeResources(stderrOf(req.Streams), dead)
	if err != nil {
		return removed, notRunning(string(rt), "")
	}
	// And their work directories, as reap removes a build's (DRV-27). One
	// that cannot be removed, such as another user's in a shared temporary
	// directory, is reported and passed over.
	w := stderrOf(req.Streams)
	n, err := removeWorkDirs(w, req.TempDir, dead)
	if err != nil {
		fmt.Fprintf(w, "warning: %v\n", err)
	}
	return removed + n, nil
}

// attach enters the held build of req.BuildID (DRV-28); finch's VM is not
// started.
func (rt onRuntime) attach(_ context.Context, req *drivercmd.AttachRequest) (int, error) {
	return (&runner{runtime: string(rt)}).Attach(req.BuildID, stdinOf(req.Streams),
		stdoutOf(req.Streams), stderrOf(req.Streams))
}

// useRuntime makes rt the runtime ctrctl and the listings run.
func useRuntime(rt string) { ctrctl.Cli = []string{rt} }

// The streams of a command that inherits the terminal; nil is the
// process's own.
func stdinOf(s drivercmd.Streams) io.Reader {
	if s.Stdin == nil {
		return os.Stdin
	}
	return s.Stdin
}

func stdoutOf(s drivercmd.Streams) io.Writer {
	if s.Stdout == nil {
		return os.Stdout
	}
	return s.Stdout
}

func stderrOf(s drivercmd.Streams) io.Writer {
	if s.Stderr == nil {
		return os.Stderr
	}
	return s.Stderr
}
