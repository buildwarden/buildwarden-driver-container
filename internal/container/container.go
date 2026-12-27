// Package container implements the container-based build driver.
//
// It follows the shared bootstrap model (docs/development/bootstrap.md):
//
//  1. isolate: a holder container owns the build's network namespace, and a
//     privileged sidecar applies the iptables rules to it, before anything
//     from the build image exists;
//  2. deliver the executor: the build container is created (not started) in
//     the holder's namespace with warden-io initialize as its entrypoint, and
//     warden-io is copied in; the build link is checked (DRV-82);
//  3. start: once warden has claimed the relay, the container is started and
//     warden-io initialize bootstraps itself from the relay. The host runs
//     nothing inside it afterwards.
//
// The relay container's egress is bounded by the same sidecar in its own
// namespace. All of it, the check included, comes before relay-started, so a
// refusal is the driver refusing the build (DRV-54's first row).
package container

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lesiw/ctrctl"

	"github.com/buildwarden/buildwarden-driver-container/internal/container/guestfiles"
	"github.com/buildwarden/buildwarden/driver"
	"github.com/buildwarden/buildwarden/relaycfg"
)

// Version is the driver binary's version, stamped at build time; "dev" for
// a build from the source tree.
var Version = "dev"

// runner runs builds inside containers on one runtime, with network
// isolation enforced by iptables.
type runner struct {
	runtime string // "finch", "podman" or "docker", supportedRuntime's own
	relay   relayChoice
	// startFinchVM is a detected finch whose VM is stopped, for run's first
	// engine call to start (resolveBuildRuntime).
	startFinchVM bool
}

// build holds the mutable state for a single build invocation.
type build struct {
	d               *runner
	req             *driver.BuildRequest
	buildContainer  string
	holderContainer string
	relayContainer  string
	relayImage      string
	holderImage     string
	netnsImage      string
	baseImage       string
	buildID         string
	// outputDir is where relay.log and console.log go: the build's
	// diagnostics directory.
	outputDir       string
	subnet          subnet
	isolatedNetwork string
	// relayWant is what the relay's namespace must hold (relayReference),
	// which the per-build check compares with.
	relayWant namespaceDump
	// relayDNS are the resolvers the relay's firewall lets it ask, which
	// its claim gives it.
	relayDNS []netip.Addr
	// strays are containers a fault added (buildlinkfault), removed at
	// teardown.
	strays []string
	// workDir is this build's private scratch directory (driver.NewWorkDir).
	// It holds the staged build script, the executor and the support
	// images' build contexts; nothing is written into the user's build
	// context.
	workDir string
}

// Run is the driver's run of one build (specs/driver-contract/v1.md, The
// build): it starts the relay container with the claim token, isolates it
// and the build's network namespace, creates the build container and checks
// the build link, then reports the relay through host, and once warden has
// claimed it starts the build container. In mode build it reports the
// build container's exit (container wait) as exited; in mode shell it starts
// the container held (initialize --hold) and reports it started once setup
// is done, so that Attach can enter it. It tears everything down when
// host.Wait returns. Run keeps nothing, so it returns no kept names.
func (d *runner) Run(ctx context.Context, req *driver.BuildRequest, start *driver.Start,
	host driver.Host) ([]string, error) {
	ctrctl.Cli = []string{d.runtime}
	b := &build{d: d, req: req, buildID: start.BuildID, outputDir: start.DiagnosticsDir}
	defer b.teardown()

	env, err := b.setup(ctx)
	if err != nil {
		return nil, err
	}
	logInfo(req, "Starting relay...")
	claimAddr, err := b.startRelayContainer(start.ClaimToken)
	if err != nil {
		return nil, err
	}
	if err := b.isolateRelay(); err != nil {
		return nil, err
	}
	hold := start.Mode == driver.ModeShell
	if err := b.prepareEnvironment(hold); err != nil {
		return nil, err
	}
	// The runtime assigns the relay's address, so the claim names no link.
	if err := host.ClaimRelay(ctx, driver.RelayStarted{
		Claim: driver.ClaimEndpoint{Network: driver.ClaimTCP, Address: claimAddr},
		ClaimValues: driver.ClaimValues{Environment: env,
			UpstreamDNS: driver.UpstreamDNS(b.relayDNS)},
		GuestOS: "linux",
	}); err != nil {
		return nil, err
	}
	if hold {
		return nil, b.runHeld(ctx, host)
	}
	logInfo(req, "Starting build container...")
	if err := b.startBuildContainer(); err != nil {
		return nil, err
	}
	stopWatch := b.watchExit(host)
	defer stopWatch()
	if err := host.Started(); err != nil {
		return nil, err
	}
	logInfo(req, "Executing build...")
	host.Wait(ctx)
	return nil, nil
}

// runHeld starts the build container, created held, and then holds it
// (hold).
func (b *build) runHeld(ctx context.Context, host driver.Host) error {
	if err := b.startBuildContainer(); err != nil {
		return err
	}
	return b.hold(ctx, host)
}

// hold starts the waiter on the running held container, waits until
// initialize --hold has finished setup, and reports the environment started,
// so that Attach can enter it; it returns when host.Wait does. A stop that
// comes during the setup ends the wait for it.
//
// The waiter is the same as mode build's, so that clean's process scan keeps
// a shell session while this driver runs (liveBuilds), but its result is not
// reported: a held container that stops during setup fails the wait for it,
// and after setup the session ends when warden stops it (DRV-53). The waiter
// returns once teardown removes the container.
func (b *build) hold(ctx context.Context, host driver.Host) error {
	go containerWait(b.waitArgs())
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		host.Wait(wctx)
		close(stopped)
		cancel()
	}()
	if err := b.waitHeld(wctx); err != nil {
		select {
		case <-stopped:
			return nil // warden stopped the build during the setup
		default:
			return err
		}
	}
	if err := host.Started(); err != nil {
		return err
	}
	logInfo(b.req, "Dropping into shell (exit to tear down)...")
	<-stopped
	return nil
}

// watchExit reports the build container's exit through host as exited, with
// the last lines of its console, which hold warden-io's own messages when it
// failed before the build ran. The returned function stops the watch and
// returns once no report can follow, so that none is made after Run returns.
func (b *build) watchExit(host driver.Host) func() {
	exited := make(chan struct{})
	var code int
	args := b.waitArgs()
	go func() {
		code = containerWait(args)
		close(exited)
	}()
	return driver.WatchExit(host, driver.ExitedBuild, exited, func() string {
		return fmt.Sprintf("warden-io exited with code %d:\n%s", code, b.consoleTail())
	})
}

// containerWait runs the waiter's command line, args (waitArgs), and returns
// the build container's exit code (-1 if the runtime does not report one).
// Its caller builds args before starting it, so that the waiter's goroutine
// does not read ctrctl.Cli.
func containerWait(args []string) int {
	out, err := exec.Command(args[0], args[1:]...).Output()
	if err != nil {
		return -1
	}
	code, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return -1
	}
	return code
}

// waitArgs is the waiter's command line: `<runtime> container wait
// warden-build-<id>`. It names the container, not the ID create returned,
// because clean's process scan knows a live build by that name under a live
// driver (liveBuilds).
func (b *build) waitArgs() []string {
	return append(slices.Clone(ctrctl.Cli), "container", "wait",
		buildContainerName(b.buildID))
}

// consoleTail returns the last lines of the build container's console, which
// holds warden-io's own messages when it fails before the relay is reachable.
func (b *build) consoleTail() string {
	return lastLines(containerLogs(b.buildContainer))
}

// lastLines are the last lines of a container's log, enough for its error.
func lastLines(log string) string {
	lines := strings.Split(strings.TrimRight(log, "\n"), "\n")
	if len(lines) > 20 {
		lines = lines[len(lines)-20:]
	}
	return strings.Join(lines, "\n")
}

func containerLogs(name string) string {
	args := append(ctrctl.Cli, "logs", name)
	out, _ := exec.Command(args[0], args[1:]...).CombinedOutput()
	return string(out)
}

// Attach opens an interactive shell in the held build container of build
// buildID on stdin, stdout and stderr, and returns the shell's exit code. The
// shell sources the environment initialize --hold recorded, and runs under a
// wrapper that records its exit status: with a TTY, finch delivers nerdctl's
// "exit code N" line on the terminal stream, not stderr, and its own exit
// status is always 1. An error is the attach's own failure: no held
// environment of that build, or a runtime that could not run the shell.
func (d *runner) Attach(buildID string, stdin io.Reader, stdout,
	stderr io.Writer) (int, error) {
	ctrctl.Cli = []string{d.runtime}
	b := &build{d: d, buildContainer: buildContainerName(buildID)}
	if !b.containerRunning() {
		return 0, driver.Fixable("start a shell with warden shell",
			"no held shell environment of build %s (container %s is not running)",
			buildID, b.buildContainer)
	}
	_, err := ctrctl.ContainerExec(
		&ctrctl.ContainerExecOpts{
			Cmd: &exec.Cmd{
				Stdin:  stdin,
				Stdout: stdout,
				Stderr: stderr,
			},
			Interactive: true,
			Tty:         true,
		},
		b.buildContainer,
		"sh", "-c", ". "+shellEnvFile+"; sh; s=$?; echo $s > "+shellExitFile+"; exit $s",
	)
	if err == nil {
		return 0, nil
	}
	// The shell's own exit status is the user's, not a failure of the attach.
	if code, ok := b.shellExitCode(err); ok {
		return code, nil
	}
	return 0, fmt.Errorf("attaching to the build container: %w", err)
}

// buildContainerName is the name of build buildID's build container.
func buildContainerName(buildID string) string { return "warden-build-" + buildID }

// shellEnvFile is where initialize --hold records the build environment once
// setup is done (warden-io's shellEnvPath on Linux).
const shellEnvFile = "/etc/warden/shell.env"

// shellExitFile is where the shell wrapper records the shell's exit status.
const shellExitFile = "/.warden/shell-exit"

// holdTimeout bounds how long initialize --hold may take to set up.
const holdTimeout = 2 * time.Minute

// waitHeld waits until initialize --hold has finished setup. Interactive
// debugging is exempt from BOOT-03 once setup is done; these probes only look.
func (b *build) waitHeld(ctx context.Context) error {
	deadline := time.Now().Add(holdTimeout)
	for time.Now().Before(deadline) {
		if _, err := ctrctl.ContainerExec(nil, b.buildContainer,
			"test", "-f", shellEnvFile); err == nil {
			return nil
		}
		if !b.containerRunning() {
			return fmt.Errorf("build environment setup failed:\n%s", b.consoleTail())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return fmt.Errorf("build environment setup timed out:\n%s", b.consoleTail())
}

func (b *build) containerRunning() bool {
	args := append(ctrctl.Cli, "container", "inspect",
		"--format", "{{.State.Running}}", b.buildContainer)
	out, err := exec.Command(args[0], args[1:]...).Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

// shellExitCode returns the exit status of the interactive shell, preferring
// the one its wrapper recorded over the runtime CLI's own exit status.
func (b *build) shellExitCode(execErr error) (int, bool) {
	out, err := ctrctl.ContainerExec(nil, b.buildContainer, "cat", shellExitFile)
	if err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(out)); err == nil {
			return n, true
		}
	}
	return execExitCode(execErr, "")
}

// --- build lifecycle ---

// containerfileName is the Containerfile for a message: its path when the
// request has one, which a driver binary's start message does not carry.
func containerfileName(path string) string {
	if path == "" {
		return "the build's Containerfile"
	}
	return path
}

// setup readies everything the relay and the build container need: the
// work directory, the executor, the support and relay images, the base image
// and its environment record, and the build's network. It returns the
// environment record, nil when it could not be read.
func (b *build) setup(ctx context.Context) (*relaycfg.Environment, error) {
	logInfo(b.req,
		fmt.Sprintf("Build ID: %s", b.buildID))

	var err error
	if b.workDir, err = driver.NewWorkDir(b.req, "container-"+b.buildID); err != nil {
		return nil, err
	}
	// warden translated the Containerfile on the host and staged the script,
	// a build input the guest fetches from the relay (BOOT-04).
	b.baseImage = b.req.BaseImage
	if b.baseImage == "" {
		return nil, driver.Fixable("give the Containerfile a FROM image the container "+
			"runtime can pull",
			"%s names no base image to run (FROM scratch, or none)",
			containerfileName(b.req.Containerfile))
	}

	if err := b.stageExecutor(); err != nil {
		return nil, err
	}
	// Before the relay's image, so that a development build outside its source
	// tree, which cannot make the holder, fails with nothing downloaded or built.
	if err := b.resolveSupportImages(); err != nil {
		return nil, err
	}
	if err := b.resolveRelayImage(ctx); err != nil {
		return nil, err
	}

	env, err := b.pullBaseImage()
	if err != nil {
		return nil, err
	}

	logInfo(b.req, "Allocating network...")
	sub, err := allocateNetwork(b.d.runtime, "warden-"+b.buildID, stderrOfReq(b.req))
	if err != nil {
		return nil, err
	}
	b.subnet = sub
	b.isolatedNetwork = "warden-" + b.buildID
	return env, nil
}

// pullBaseImage pulls the base image and returns its environment record.
func (b *build) pullBaseImage() (*relaycfg.Environment, error) {
	logInfo(b.req,
		fmt.Sprintf("Pulling image: %s", b.baseImage))
	if err := b.pullImage(b.baseImage); err != nil {
		return nil, err
	}

	env, err := imageEnvironment(b.baseImage)
	if err != nil {
		logWarn(b.req,
			fmt.Sprintf(
				"failed to record environment: %s", err))
		return nil, nil
	}
	return env, nil
}

// prepareEnvironment runs the bootstrap up to the start: isolate, deliver
// the executor, and check the build link. With hold, initialize stops after
// setup for an interactive shell.
func (b *build) prepareEnvironment(hold bool) error {
	if err := b.startHolder(); err != nil {
		return err
	}
	if err := b.isolate(); err != nil {
		return err
	}
	if err := b.createBuildContainer(hold); err != nil {
		return err
	}
	if err := b.copyExecutor(); err != nil {
		return err
	}
	return b.checkBuildLink()
}

// startBuildContainer starts the build container, once warden has claimed
// the relay.
func (b *build) startBuildContainer() error {
	if _, err := ctrctl.ContainerStart(nil, b.buildContainer); err != nil {
		return fmt.Errorf("error starting build container: %w", err)
	}
	return nil
}

// buildWorkdir is where build commands start; initialize creates it.
const buildWorkdir = "/work"

// startHolder starts the namespace holder on the build network. DNS and the
// relay's reserved names are set here: a container sharing the holder's
// namespace cannot set its own.
func (b *build) startHolder() error {
	out, err := runCLI("container", "run",
		"--detach",
		"--name", holderName(b.buildID),
		"--network", b.isolatedNetwork,
		"--dns", b.subnet.RelayIP,
		"--add-host", "artifacts:"+b.subnet.RelayIP,
		"--add-host", "cwd:"+b.subnet.RelayIP,
		"--cap-drop", "ALL",
		"--read-only",
		"--security-opt", "no-new-privileges",
		b.holderImage,
	)
	if err != nil {
		return fmt.Errorf("error starting namespace holder: %w", err)
	}
	b.holderContainer = out
	return nil
}

// isolate applies the build namespace's rules (buildNamespaceScript) to the
// holder's namespace from the privileged sidecar, before the build container
// exists (BOOT-01).
func (b *build) isolate() error {
	if _, err := b.sidecar("container:"+b.holderContainer,
		buildNamespaceScript(b.subnet.RelayIP)); err != nil {
		return fmt.Errorf("network isolation failed: %w", err)
	}
	return nil
}

// isolateRelay bounds the relay container's egress (relayNamespaceScript)
// from the privileged sidecar in its namespace, before relay-started, and
// keeps the resolvers it opened for the claim and what the namespace must
// then hold for the per-build check. A relay that has stopped is reported as
// such: looked for before the sidecar joins its namespace, and after, since
// it can stop in between.
func (b *build) isolateRelay() error {
	if err := faultBeforeRelayIsolation(b); err != nil {
		return err
	}
	if err := b.relayStopped(); err != nil {
		return err
	}
	out, err := b.sidecar("container:"+b.relayContainer, relayNamespaceScript())
	if stopped := b.relayStopped(); stopped != nil {
		return stopped
	}
	if err != nil {
		return fmt.Errorf("relay isolation failed: %w", err)
	}
	before, after, ok := strings.Cut(out, relayApplied+"\n")
	if !ok {
		return fmt.Errorf("relay isolation failed: the sidecar printed no %q line: %s",
			relayApplied, firstLine([]byte(out)))
	}
	b.relayDNS, after, err = cutResolvers(after)
	if err != nil {
		return err
	}
	b.relayWant = relayReference(before, after)
	return nil
}

// createBuildContainer creates, but does not start, the build container in
// the holder's isolated namespace, with warden-io initialize as its
// entrypoint. Nothing from the image runs until the executor is in place. It
// has no NET_RAW, whose packet sockets bypass netfilter, and no way to gain
// a privilege: the script runs as root, and USER is refused in translation.
func (b *build) createBuildContainer(hold bool) error {
	args := []string{"container", "create",
		"--cap-drop", "NET_RAW",
		"--security-opt", "no-new-privileges",
		"--name", buildContainerName(b.buildID),
		"--network", "container:" + b.holderContainer,
		"--user", "0",
		"--entrypoint", executorPath,
		b.baseImage,
		"initialize",
		"--gateway=" + b.subnet.RelayIP,
		"--workdir=" + buildWorkdir,
	}
	if hold {
		args = append(args, "--hold")
	}
	out, err := runCLI(faultCreateArgs(args, b.workDir)...)
	if err != nil {
		return fmt.Errorf("error creating build container: %w", err)
	}
	b.buildContainer = out
	return nil
}

// executorPath is where warden-io lands in the build container.
const executorPath = "/.warden/warden-io"

// copyExecutor copies warden-io into the created container (BOOT-02). docker
// and podman take a tar stream built here, so the file mode is warden's and
// not the host filesystem's (a Windows host has no exec bit). nerdctl (finch)
// takes the staged directory, from a macOS or Linux host that keeps the mode.
func (b *build) copyExecutor() error {
	switch filepath.Base(b.d.runtime) {
	case "finch", "nerdctl":
		_, err := ctrctl.ContainerCp(nil,
			filepath.Dir(b.executorStagePath())+"/.",
			b.buildContainer+":"+filepath.ToSlash(filepath.Dir(executorPath)))
		if err != nil {
			return fmt.Errorf("error copying warden-io into the build container: %w",
				err)
		}
		return nil
	}
	bin, err := os.ReadFile(b.executorStagePath())
	if err != nil {
		return err
	}
	stream, err := executorTar(bin)
	if err != nil {
		return err
	}
	args := append(ctrctl.Cli, "container", "cp", "-", b.buildContainer+":/")
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdin = bytes.NewReader(stream)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("error copying warden-io into the build container: %w: %s",
			err, strings.TrimSpace(string(out)))
	}
	return nil
}

// executorTar is a tar stream holding /.warden/warden-io, mode 0755, owned by
// root.
func executorTar(bin []byte) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	now := time.Now()
	dir := strings.TrimPrefix(filepath.ToSlash(filepath.Dir(executorPath)), "/") + "/"
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: dir, Mode: 0o755,
		ModTime: now}); err != nil {
		return nil, err
	}
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg,
		Name: strings.TrimPrefix(executorPath, "/"), Mode: 0o755, Size: int64(len(bin)),
		ModTime: now}); err != nil {
		return nil, err
	}
	if _, err := tw.Write(bin); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// runCLI runs the container runtime and returns its trimmed stdout, with its
// stderr in the error.
func runCLI(args ...string) (string, error) {
	full := append(append([]string{}, ctrctl.Cli...), args...)
	out, err := exec.Command(full[0], full[1:]...).Output()
	if err != nil {
		return "", withStderr(err)
	}
	return strings.TrimSpace(string(out)), nil
}

// withStderr adds what a runtime command printed on standard error to its
// error, when it printed anything.
func withStderr(err error) error {
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(ee.Stderr) > 0 {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(ee.Stderr)))
	}
	return err
}

// relayPublishAttempts bounds how many host ports startRelayContainer tries
// before giving up on publishing the claim port.
const relayPublishAttempts = 8

// startRelayContainer starts the relay unconfigured, with its claim port
// published on host loopback only, and returns that host address. Nothing is
// mounted: the relay reaches its collector over the session's tunnel.
//
// The host port is chosen here rather than left to the runtime: nerdctl
// (finch) hands the SAME ephemeral port to containers started concurrently,
// so two builds would dial one relay. An explicit host port is reserved
// atomically by the runtime (a second bind is refused), so a collision with
// another build or process surfaces as a start error and is retried.
func (b *build) startRelayContainer(claimToken string) (string, error) {
	name := relayName(b.buildID)
	var lastErr error
	for range relayPublishAttempts {
		hostPort, err := driver.FreeLoopbackPort()
		if err != nil {
			return "", fmt.Errorf("finding a free loopback port: %w", err)
		}
		args := append(slices.Clone(ctrctl.Cli), b.relayRunArgs(hostPort, claimToken)...)
		var stderr strings.Builder
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err == nil {
			b.relayContainer = strings.TrimSpace(string(out))
			return net.JoinHostPort("127.0.0.1", strconv.Itoa(hostPort)), nil
		}
		lastErr = b.relayNotStarted(err, strings.TrimSpace(stderr.String()))
		// docker/podman leave a Created container behind on a failed
		// publish, or an image with nothing to run; clear the name before
		// retrying with another port, or failing.
		_, _ = ctrctl.ContainerRm(&ctrctl.ContainerRmOpts{Force: true}, name)
		if !isPortConflict(stderr.String()) {
			break
		}
	}
	return "", lastErr
}

// isPortConflict reports whether a runtime's start error means the chosen
// host port was already taken (wording differs across docker, nerdctl and
// podman).
func isPortConflict(stderr string) bool {
	s := strings.ToLower(stderr)
	for _, m := range []string{
		"port is already allocated",
		"address already in use",
		"bind for",
	} {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

func (b *build) pullImage(image string) error {
	args := append(ctrctl.Cli, "pull", image)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf(
			"error pulling image %s: %w", image, err)
	}
	return nil
}

// guestFiles is warden-io as the driver embeds it; tests replace it.
var guestFiles = guestfiles.WardenIO

// stageExecutor writes the embedded warden-io into the work directory, for
// copyExecutor.
func (b *build) stageExecutor() error {
	bin, err := guestFiles()
	if err != nil {
		return err
	}
	dest := b.executorStagePath()
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dest, bin, 0o755)
}

// executorStagePath is warden-io, the one file the build container receives
// from the host (BOOT-02).
func (b *build) executorStagePath() string {
	return filepath.Join(b.workDir, "executor", filepath.Base(executorPath))
}

func (b *build) teardown() {
	logInfo(b.req, "Tearing down environment...")

	if b.relayContainer != "" && b.outputDir != "" {
		b.collectLogs()
	}

	if b.workDir != "" {
		_ = os.RemoveAll(b.workDir)
	}

	for _, c := range append([]string{b.buildContainer, b.relayContainer,
		b.holderContainer}, b.strays...) {
		if c == "" {
			continue
		}
		_, err := ctrctl.ContainerRm(
			&ctrctl.ContainerRmOpts{Force: true, Volumes: true}, c)
		if err != nil {
			logWarn(b.req, fmt.Sprintf(
				"container cleanup: %s", err))
		}
	}
	if b.isolatedNetwork != "" {
		_, err := ctrctl.NetworkRm(
			nil, b.isolatedNetwork)
		if err != nil {
			logWarn(b.req, fmt.Sprintf(
				"network cleanup: %s", err))
		}
	}
}

// collectLogs keeps the relay's log and the build container's console
// (warden-io's own messages and the build's output as the guest printed it).
func (b *build) collectLogs() {
	logsArgs := append(ctrctl.Cli,
		"logs", b.relayContainer)
	cmd := exec.Command(logsArgs[0], logsArgs[1:]...)
	if out, err := cmd.CombinedOutput(); err == nil && len(out) > 0 {
		os.WriteFile(filepath.Join(b.outputDir, "relay.log"), out, 0644) //nolint:errcheck
	}
	if b.buildContainer != "" {
		if out := containerLogs(b.buildContainer); out != "" {
			os.WriteFile( //nolint:errcheck
				filepath.Join(b.outputDir, "console.log"), []byte(out), 0644)
		}
	}
}

// logInfo writes an informational message to stderr via the
// request's Stderr writer, or os.Stderr if not set.
func logInfo(req *driver.BuildRequest, msg string) {
	fmt.Fprintf(stderrOfReq(req), "[warden] %s\n", msg)
}

// logWarn writes a warning message to stderr.
func logWarn(req *driver.BuildRequest, msg string) {
	fmt.Fprintf(stderrOfReq(req), "[warden] WARNING: %s\n", msg)
}

// stderrOfReq is the driver's standard error for req, where the [warden]
// lines go.
func stderrOfReq(req *driver.BuildRequest) io.Writer {
	if req.Stderr == nil {
		return os.Stderr
	}
	return req.Stderr
}
