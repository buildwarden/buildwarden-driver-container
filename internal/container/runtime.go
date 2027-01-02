package container

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/buildwarden/buildwarden/driver"
)

// Names are the drivers this program is, each the name of the one container
// runtime it runs. Which of them a process is comes from its file's name
// (drivercmd.MainOf), so the runtime's program is one of these three strings,
// and no flag, variable or file reaches that choice.
var Names = []string{"finch", "podman", "docker"}

// lookPath finds the runtime on PATH. Tests limit it to their fake runtimes'
// directory, which PATH alone cannot do on Windows, where PATH keeps System32
// for the fakes' interpreter and System32 can hold the host's own docker.exe
// (TEST-04).
var lookPath = exec.LookPath

// keyInFile words a source the kit gives for a key read from a file,
// "<file> [table] key", as the driver's messages put it: "[table] key in
// <file>". Another source is returned as it is.
func keyInFile(source string) string {
	i := strings.LastIndex(source, " [")
	if i < 0 {
		return source
	}
	return source[i+1:] + " in " + source[:i]
}

// checkInstalled refuses the runtime rt unless it is on PATH. It makes no engine
// call: one whose engine is down fails the build's first one (checkEngine), and
// doctor asks it (doctorRuntime). run's probe and doctor call it; warden, which
// looks for the program that describe names, has refused a build before either.
func checkInstalled(rt string) error {
	if _, err := lookPath(rt); err != nil {
		return driver.Fixable(runtimeInstallHint(rt)+orAnother,
			"container runtime %s is not installed (not found on PATH)", rt)
	}
	return nil
}

// orAnother ends the fix of a runtime a build cannot use: warden names the
// drivers of the others.
const orAnother = ", or choose another of finch, podman and docker with --driver"

// doctorChecks ends the fix of a build: the command that checks the runtime.
func doctorChecks(rt string) string { return "; warden doctor --driver " + rt + " checks it" }

// doctorRuntime is doctor's check of the runtime rt: on PATH, its engine on this
// machine, and up, as it answers its check within engineTimeout. note is a line
// to print under its name.
//
// Doctor never starts finch's VM. A stopped one is what a build would start when
// start_vm is true: doctor reports it, with the note, and is not blocked; with the
// setting false it is blocked, as the build would fail.
func doctorRuntime(rt string, set driver.Settings) (note string, err error) {
	if err := checkInstalled(rt); err != nil {
		return "", err
	}
	// An engine off this machine is refused before it is asked anything:
	// one that does not answer is remote, not stopped.
	if _, err := checkEngineLink(rt); err != nil {
		return "", err
	}
	if !checksVMStatus(rt) {
		if !runtimeAnswers(rt, engineTimeout) {
			return "", notRunning(rt, orAnother)
		}
		return "", nil
	}
	vm := finchVMState(engineTimeout)
	if vm.state == vmRunning {
		return "", nil
	}
	offWhere := ""
	if vm.state == vmStopped {
		start, where := startFinchVM(set)
		if start {
			return "finch's VM is stopped; a build starts it ([driver.finch] " +
				"start_vm is true, " + where + "); to start it now: " +
				"finch vm start", nil
		}
		offWhere = where
	}
	return "", finchVMError(vm, offWhere, orAnother)
}

// seconds words d in seconds, as messages put it: "3 s".
func seconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', -1, 64) + " s"
}

// runtimeInstallHint is how to install the runtime name.
func runtimeInstallHint(name string) string {
	switch name {
	case "finch":
		return "install Finch (brew install --cask finch && finch vm init)"
	case "podman":
		return "install Podman"
	default:
		return "install Docker"
	}
}

// engineTimeout bounds each query of the runtime: its check, by doctor and by the
// build's first engine call (checkEngine), and its configuration (engine.go). It
// is time for an engine that is slow to answer. Tests shorten it.
var engineTimeout = 10 * time.Second

// versionQuery is the command that asks the runtime name for its engine's
// version: the cheapest call that reaches the engine and fails when the
// engine is down, where `info` makes the engine walk its storage and
// plugins and can take longer than the timeout on a host whose engine is up.
// docker exits non-zero when its daemon does not answer.
// podman fails the same way when its machine is stopped (macOS, Windows);
// on Linux it has no server, and the template falls back to the client's
// version. It is finch's query only on Linux, where finch has no VM
// (finchHasVM): on macOS, finch v1.19.0's `version` (and its `info`)
// starts a stopped VM and exits 0 once it is up, about 12 s later, so it
// is not a check there (finch-version-starts-vm). finch has no
// Server.Version, and older releases have no --format, so it is run bare.
func versionQuery(name string) []string {
	if name == "finch" {
		return []string{"version"}
	}
	return []string{"version", "--format", "{{.Server.Version}}"}
}

// versionCommand is versionQuery as a user would type it, for messages.
func versionCommand(name string) string {
	args := versionQuery(name)
	if len(args) > 1 {
		return name + " " + args[0] + " " + args[1] + " '" + args[2] + "'"
	}
	return name + " " + args[0]
}

// checksVMStatus is whether the runtime name is checked by its VM's state
// (finchVMState), not by its version query: finch where it has a VM.
func checksVMStatus(name string) bool { return name == "finch" && finchHasVM }

// checkQuery is the runtime name's check: `vm status` for finch with a VM,
// else its version query.
func checkQuery(name string) []string {
	if checksVMStatus(name) {
		return []string{"vm", "status"}
	}
	return versionQuery(name)
}

// checkCommand is the runtime name's check as a user would type it, for
// messages: `finch vm status` or its version query.
func checkCommand(name string) string {
	if checksVMStatus(name) {
		return name + " " + strings.Join(checkQuery(name), " ")
	}
	return versionCommand(name)
}

// runtimeAnswers reports whether name is up within timeout: for finch with
// a VM, whether `finch vm status` says Running; for another, whether its
// version query succeeds and prints a version: an empty one is a docker
// whose Server section is empty, not an engine that is up. A query that
// exits 0 and prints a version while a child it left holds stdout ends in
// exec.ErrWaitDelay, and its engine is up.
func runtimeAnswers(name string, timeout time.Duration) bool {
	if checksVMStatus(name) {
		return finchVMState(timeout).state == vmRunning
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, versionQuery(name)...)
	// A child of the runtime's CLI (finch's limactl, say) can outlive it
	// when it is killed and hold stdout open; WaitDelay stops Output
	// waiting for it.
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return false
	}
	return strings.TrimSpace(string(out)) != ""
}

// finchHasVM is whether finch runs in a VM on this host, by its platform:
// on macOS and Windows it does, and its check is `finch vm status`; on
// Linux it runs without one, has no vm command, and keeps its version query.
// It is never a fallback taken when one query fails.
// Tests set it, to check both on every platform.
var finchHasVM = runtime.GOOS != "linux"

// The states `finch vm status` prints. Only a stopped VM can be started;
// finch vm init creates one that does not exist, which is setup.
const (
	vmRunning     = "Running"
	vmStopped     = "Stopped"
	vmNonexistent = "Nonexistent"
)

// finchVM is what `finch vm status` said.
type finchVM struct {
	// state is vmRunning, vmStopped or vmNonexistent; "" when the query
	// failed, timed out or printed anything else.
	state string
	// said is the first line finch printed, its stdout's or else its
	// stderr's, for the error.
	said string
	// timedOut is a query that did not end within its timeout, waited: no
	// state, and not a VM known to be down.
	timedOut bool
	waited   time.Duration
}

// finchVMState asks finch for its VM's state with `finch vm status`,
// within timeout. The query never starts the VM, where finch's version
// query, v1.19.0 found, does. Its trimmed stdout, on an exit of 0, is the
// state.
func finchVMState(timeout time.Duration) finchVM {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "finch", "vm", "status")
	// As in runtimeAnswers: limactl can outlive finch and hold stdout.
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	vm := finchVM{said: firstLine(out)}
	if vm.said == "" {
		vm.said = firstLine(stderr.Bytes())
	}
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		vm.timedOut, vm.waited = ctx.Err() != nil, timeout
		return vm
	}
	switch s := strings.TrimSpace(string(out)); s {
	case vmRunning, vmStopped, vmNonexistent:
		vm.state = s
	}
	return vm
}

// finchVMProblem words what is wrong with finch's VM as vm says, to follow
// "is installed but", and its fix.
func finchVMProblem(vm finchVM) (what, fix string) {
	switch vm.state {
	case vmStopped:
		return "its VM is not running (`finch vm status`: Stopped)",
			"start its VM: finch vm start"
	case vmNonexistent:
		return "has no VM (`finch vm status`: Nonexistent)", "create it: finch vm init"
	}
	return "`finch vm status` failed: " + vmSaid(vm), "check finch: finch vm status"
}

// vmStateWord words what finch's status query gave: its state, else as
// vmSaid does.
func vmStateWord(vm finchVM) string {
	if vm.state != "" {
		return vm.state
	}
	return vmSaid(vm)
}

// vmSaid words what finch's status query gave that is not a state: no
// answer in time, or its first line, quoted, as it may hold anything.
func vmSaid(vm finchVM) string {
	if vm.timedOut {
		return "no answer within " + seconds(vm.waited)
	}
	return strconv.Quote(vm.said)
}

// finchVMError is the error for a finch whose VM is not running, as vm says.
// offWhere is where start_vm is false, as startFinchVM words it, when a command
// read it and it is, and "" otherwise; rest ends the fix.
func finchVMError(vm finchVM, offWhere, rest string) error {
	what, fix := finchVMProblem(vm)
	fix += rest
	if offWhere != "" {
		fix += "; a build starts it itself when [driver.finch] start_vm is true, and " +
			"it is false " + offWhere
	}
	return driver.Fixable(fix, "container runtime finch is installed but %s", what)
}

// finchVMDidNotStart is the error for a `finch vm start` that failed, how
// saying how: its exit status, or the state finch gave after it.
func finchVMDidNotStart(how string) error {
	return driver.Fixable("start it by hand and see finch's error: finch vm start",
		"container runtime finch's VM did not start (`finch vm start`%s)", how)
}

// firstLine is the first line of b that is not blank, trimmed.
func firstLine(b []byte) string {
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

// notRunning is the error for the runtime name, whose engine did not answer; rest
// ends the fix. A command that acts on one runtime alone, as clean, gives "".
func notRunning(name, rest string) error {
	return driver.Fixable(runtimeStartHint(name)+rest,
		"container runtime %s is installed but not running (`%s` failed)",
		name, checkCommand(name))
}

// runtimeStartHint is the command that starts a stopped runtime.
func runtimeStartHint(name string) string {
	switch name {
	case "finch":
		return "start its VM: finch vm start (or finch vm init the first time)"
	case "podman":
		return "start its machine: podman machine start " +
			"(or podman machine init the first time)"
	default:
		return "start Docker (Docker Desktop, or the docker service)"
	}
}

// checkRelayImage refuses a relay image that is not shaped like an image
// reference. The value goes to `<runtime> pull` and to the container's
// creation as one argument, so one that starts with "-" would be read as an
// option, and a space or a control character has no place in a reference.
// A control character here is any that does not print: the C0 and C1
// controls, and the format characters (a right-to-left override, a
// zero-width space, a byte order mark) that reorder or hide the text around
// them where the value is printed; a byte that is not valid UTF-8 too.
// Empty is no image named. "dev" once built the relay from source, which the
// driver no longer does, and gets its own words. Nothing more of a reference
// is checked here, which the runtime's own error does.
func checkRelayImage(img, source string) error {
	switch img {
	case "":
		return nil
	case "dev":
		return driver.Fixable("remove it to use the released relay, or set relay_source "+
			"to a relay binary you built",
			"%s is \"dev\": the driver no longer builds a relay from source",
			keyInFile(source))
	}
	bad := strings.HasPrefix(img, "-") || strings.IndexFunc(img, func(r rune) bool {
		return r == ' ' || r == utf8.RuneError || !unicode.IsPrint(r)
	}) >= 0
	if !bad {
		return nil
	}
	return driver.Fixable("set it to an image reference such as "+
		"registry.example/relay:v1, or remove it",
		"%s is %q: not an image reference", keyInFile(source), img)
}
