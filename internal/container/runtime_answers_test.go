package container

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/buildwarden/buildwarden/driver/drivercmd"
)

// reply is how a fake runtime answers its version query.
type reply int

const (
	// answers prints a server version, as an engine that is up does.
	answers reply = iota
	// fails prints the client's part and exits 1, as docker does when its
	// daemon is down and podman when its machine is stopped.
	fails
	// hangs does not return, as an engine that is starting may not.
	hangs
	// emptyServer exits 0 and prints an empty line: a docker whose Server
	// section is empty.
	emptyServer
	// slow answers after two seconds, as an engine under load may.
	slow
)

// writeRuntime writes a fake runtime name into dir that gives r to its
// check and exits 2 to any other call, so a test that passes knows the
// check was the one checkQuery names. For finch with a VM, the check is
// `vm status`: answers prints Running, fails Stopped, emptyServer an empty
// line. On Windows it is name.cmd, which PATHEXT finds as name.
func writeRuntime(t *testing.T, dir, name string, r reply) {
	t.Helper()
	query := strings.Join(checkQuery(name), " ")
	up, down := "27.3.1", "Client: Docker Engine"
	downExit := "1"
	if checksVMStatus(name) {
		up, down, downExit = vmRunning, vmStopped, "0"
	}
	if runtime.GOOS == "windows" {
		const ping = `"%SystemRoot%\System32\ping.exe" -n `
		body := map[reply]string{
			answers:     "echo " + up + "\r\nexit 0",
			fails:       "echo " + down + "\r\nexit " + downExit,
			hangs:       ping + "30 127.0.0.1\r\nexit 0",
			emptyServer: "echo.\r\nexit 0",
			slow:        ping + "3 127.0.0.1 >nul\r\necho " + up + "\r\nexit 0",
		}[r]
		// A timeout kills cmd.exe but not ping, its child, and Windows deletes
		// no directory that is a process's working directory: ping runs in
		// SystemRoot, not in the test's temporary directory.
		script := "@echo off\r\nif not \"%*\"==\"" + query + "\" exit 2\r\n" +
			"cd /d \"%SystemRoot%\"\r\n" + body + "\r\n"
		if err := os.WriteFile(filepath.Join(dir, name+".cmd"), []byte(script),
			0o755); err != nil {
			t.Fatal(err)
		}
		return
	}
	body := map[reply]string{
		answers: "echo " + up,
		fails:   "echo '" + down + "'\nexit " + downExit,
		// Not exec: the shell is what is killed, and sleep, its child,
		// still holds stdout.
		hangs:       "/bin/sleep 30",
		emptyServer: "echo",
		slow:        "/bin/sleep 2\necho " + up,
	}[r]
	writeScript(t, filepath.Join(dir, name),
		"#!/bin/sh\n[ \"$*\" = '"+query+"' ] || exit 2\n"+body+"\n")
}

// onlyOnPath makes dir the whole PATH, but for the directory Windows runs a
// batch file's interpreter from, and the only directory the driver looks a
// runtime up in. System32 can hold the host's own docker.exe, as the GitHub
// Windows runner's does, which PATH would find for a runtime dir lacks; the
// lookup in dir alone never finds it, and a runtime it finds is the first
// on PATH, so the one run (TEST-04).
func onlyOnPath(t *testing.T, dir string) {
	t.Helper()
	path := dir
	if runtime.GOOS == "windows" {
		path += string(os.PathListSeparator) +
			filepath.Join(os.Getenv("SystemRoot"), "System32")
	}
	t.Setenv("PATH", path)
	old := lookPath
	// A name with a separator is looked up as that file alone, with
	// PATHEXT's extensions on Windows.
	lookPath = func(name string) (string, error) {
		return exec.LookPath(filepath.Join(dir, name))
	}
	t.Cleanup(func() { lookPath = old })
}

// The probe asks each runtime for its engine's version, not for `info`,
// and counts it up only when the query succeeds within the timeout and
// prints a version (Decision 26, r4); finch with a VM, its VM's state,
// up only when it is Running.
func TestRuntimeAnswersItsVersionQuery(t *testing.T) {
	for _, hasVM := range []bool{false, true} {
		t.Run(fmt.Sprintf("finch with a VM %v", hasVM), func(t *testing.T) {
			withFinchVM(t, hasVM)
			runtimeAnswersEach(t)
		})
	}
}

// runtimeAnswersEach checks runtimeAnswers on each runtime and reply.
func runtimeAnswersEach(t *testing.T) {
	for _, name := range Names {
		for _, tc := range []struct {
			what string
			r    reply
			want bool
		}{
			{"answers", answers, true},
			{"fails", fails, false},
			{"hangs", hangs, false},
			{"prints an empty server version", emptyServer, false},
		} {
			t.Run(name+" "+tc.what, func(t *testing.T) {
				wantAnswers(t, name, tc.r, tc.want)
			})
		}
	}
}

// wantAnswers checks runtimeAnswers on a fake runtime name that gives r.
func wantAnswers(t *testing.T, name string, r reply, want bool) {
	t.Helper()
	dir := t.TempDir()
	writeRuntime(t, dir, name, r)
	onlyOnPath(t, dir)
	timeout := 3 * time.Second
	if r == hangs {
		timeout = 200 * time.Millisecond
	}
	start := time.Now()
	if got := runtimeAnswers(name, timeout); got != want {
		t.Errorf("runtimeAnswers(%s) = %v, want %v", name, got, want)
	}
	// The timeout, and the second a child holding stdout is given, with
	// room for a slow runner.
	if d := time.Since(start); r == hangs && d > 10*time.Second {
		t.Errorf("runtimeAnswers took %v on a runtime that hangs", d)
	}
}

// The query per runtime: docker and podman print the server's version
// (podman on Linux, which has no server, falls back to its client's), and
// finch runs its own version, which asks nerdctl in its VM.
func TestVersionQueryPerRuntime(t *testing.T) {
	for name, want := range map[string]string{
		"docker": "docker version --format '{{.Server.Version}}'",
		"podman": "podman version --format '{{.Server.Version}}'",
		"finch":  "finch version",
	} {
		if got := versionCommand(name); got != want {
			t.Errorf("versionCommand(%s) = %q, want %q", name, got, want)
		}
	}
}

// A runtime whose query fails is named with the command that was run:
// finch's version query on Linux, its VM's state where it has one.
func TestNotRunningNamesTheQuery(t *testing.T) {
	for hasVM, query := range map[bool]string{false: "finch version",
		true: "finch vm status"} {
		withFinchVM(t, hasVM)
		err := notRunning("finch", "")
		want := "container runtime finch is installed but not running " +
			"(`" + query + "` failed)"
		if err == nil || err.Error() != want {
			t.Errorf("notRunning = %v, want %q", err, want)
		}
	}
}

// shortTimeout sets engineTimeout for one test.
func shortTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	old := engineTimeout
	engineTimeout = d
	t.Cleanup(func() { engineTimeout = old })
}

// The build's first engine call waits engineTimeout for a runtime
// that is slow to answer, and no longer.
func TestEngineCheckWaitsItsTimeout(t *testing.T) {
	for _, tc := range []struct {
		name    string
		timeout time.Duration
		pass    bool
	}{
		{"a slow runtime within it", loadedRunner, true},
		{"a slow runtime past it", 200 * time.Millisecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installRuntime(t, "podman", slow)
			shortTimeout(t, tc.timeout)
			r := newRuntimeTest(t, "podman")
			err := checkEngine(context.Background(), "podman", r.settings(drivercmd.CmdRun))
			if tc.pass != (err == nil) {
				t.Fatalf("checkEngine = %v; want it to pass: %v", err, tc.pass)
			}
			if !tc.pass && !strings.Contains(asFixable(t, err).Msg, "installed but not running") {
				t.Errorf("checkEngine = %v; want installed but not running", err)
			}
		})
	}
}

// Doctor's check waits engineTimeout, as the build's first call does: a runtime
// slow to answer is not refused by doctor when a build accepts it, and one that
// hangs, or is down, is blocked with what to do. finch with a VM is asked for its VM's
// state, by a query and a wait of its own.
func TestDoctorWaitsTheEngineTimeout(t *testing.T) {
	for _, tc := range []struct {
		name, rt string
		r        reply
		timeout  time.Duration
		msg, fix string // of the refusal; none where doctor passes
	}{
		{"slow podman within it", "podman", slow, loadedRunner, "", ""},
		{"podman hangs past it", "podman", hangs, 200 * time.Millisecond,
			"installed but not running", "podman machine start"},
		{"podman's engine down", "podman", fails, loadedRunner,
			"installed but not running", "podman machine start"},
		{"slow finch within it", "finch", slow, loadedRunner, "", ""},
		{"finch hangs past it", "finch", hangs, 200 * time.Millisecond,
			"no answer within 0.2 s", "finch vm status"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withFinchVM(t, true)
			newRuntimeTest(t, tc.rt)
			installRuntime(t, tc.rt, tc.r)
			shortTimeout(t, tc.timeout)
			_, out, err := callContainer(t, tc.rt, drivercmd.CmdDoctor,
				&drivercmd.Request{Contract: 1})
			if tc.msg == "" {
				want := "container runtime: " + tc.rt + "\n"
				if out = withoutLinkLines(out); err != nil || out != want {
					t.Fatalf("doctor = %v:\n%q; want %q, unblocked", err, out, want)
				}
				return
			}
			fe := asFixable(t, err)
			if !strings.Contains(fe.Msg, tc.msg) || !strings.Contains(fe.Fix, tc.fix) {
				t.Errorf("doctor = %q, fix %q; want %q and %q", fe.Msg, fe.Fix, tc.msg,
					tc.fix)
			}
		})
	}
}

// loadedRunner is a timeout for a reply a test needs in time: on a loaded
// Windows runner a fake that answers at once has taken more than a second.
// A reply ends the wait, so its length costs nothing.
const loadedRunner = 30 * time.Second

// A runtime whose CLI prints its version and exits 0 while a child it left
// behind holds stdout open is up: Output's WaitDelay ends the wait with
// exec.ErrWaitDelay, which does not make the engine down.
func TestRuntimeAnswersWhileAChildHoldsStdout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fakes need a POSIX shell")
	}
	dir := t.TempDir()
	writeScript(t, filepath.Join(dir, "podman"),
		"#!/bin/sh\necho 27.3.1\n/bin/sleep 5 &\nexit 0\n")
	onlyOnPath(t, dir)
	if !runtimeAnswers("podman", 4*time.Second) {
		t.Fatal("runtimeAnswers = false for a runtime that printed its version " +
			"and exited 0 while its child held stdout")
	}
}
