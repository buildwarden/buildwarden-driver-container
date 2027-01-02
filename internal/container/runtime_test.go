package container

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/buildwarden/buildwarden/driver"
	"github.com/buildwarden/buildwarden/driver/drivercmd"
)

// tomlString writes v as a TOML basic string.
func tomlString(v string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range v {
		switch {
		case r == '"' || r == '\\':
			b.WriteRune('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// runtimeTest is one test's driver and its configuration: a config file in a
// project directory of its own, which is the working directory.
type runtimeTest struct {
	t       *testing.T
	name    string // the driver, and so its runtime
	project string
	file    string // the config file's path, "" for none
}

func newRuntimeTest(t *testing.T, name string) *runtimeTest {
	t.Helper()
	r := &runtimeTest{t: t, name: name, project: t.TempDir()}
	t.Chdir(r.project)
	t.Setenv("WARDEN_RELAY_IMAGE", "")
	return r
}

// configure writes body as the project's warden.toml; empty is no file.
func (r *runtimeTest) configure(body string) {
	r.t.Helper()
	if body == "" {
		r.file = ""
		return
	}
	r.file = filepath.Join(r.project, "warden.toml")
	if err := os.WriteFile(r.file, []byte(body), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// inFile is what the error calls key of the project's warden.toml.
func (r *runtimeTest) inFile(label string) string { return label + " in " + r.file }

// settings are the driver's settings for command, as the kit resolves them.
func (r *runtimeTest) settings(command string) driver.Settings {
	r.t.Helper()
	set, err := drivercmd.Resolve(r.name, settings(r.name), command, nil, r.file,
		os.Environ())
	if err != nil {
		r.t.Fatal(err)
	}
	return set
}

// runtimeCommands are the drivers' commands, called through the kit as warden
// calls them: the probe of run (build and shell), doctor, clean, reap and
// attach.
var runtimeCommands = []struct {
	name string
	call func(r *runtimeTest) error
}{
	{"the probe of run", func(r *runtimeTest) error {
		return r.call(drivercmd.CmdRun, &drivercmd.Request{Start: &driver.Start{
			Contract: 1, Probe: true, Mode: driver.ModeBuild, GuestOS: "linux",
			ConfigFile: r.file}})
	}},
	{"doctor", func(r *runtimeTest) error {
		return r.call(drivercmd.CmdDoctor, &drivercmd.Request{Contract: 1,
			ConfigFile: r.file})
	}},
	{"clean", func(r *runtimeTest) error {
		// Not the system's temporary directory, which holds the work
		// directories of the host's real builds.
		return r.call(drivercmd.CmdClean, &drivercmd.Request{Contract: 1,
			TempDir: r.t.TempDir(), ConfigFile: r.file, KeepIDs: []string{}})
	}},
	{"reap", func(r *runtimeTest) error {
		return r.call(drivercmd.CmdReap, &drivercmd.Request{Contract: 1,
			BuildID: "k3v9x2ab", TempDir: r.t.TempDir(), ConfigFile: r.file,
			StateFile: filepath.Join(r.t.TempDir(), "none.state")})
	}},
	{"attach", func(r *runtimeTest) error {
		return r.call(drivercmd.CmdAttach, &drivercmd.Request{Contract: 1,
			BuildID: "k3v9x2ab", ConfigFile: r.file,
			StateFile: filepath.Join(r.t.TempDir(), "none.state")})
	}},
}

// call runs command of the driver with req, through the kit.
func (r *runtimeTest) call(command string, req *drivercmd.Request) error {
	var out bytes.Buffer
	req.Streams = drivercmd.Streams{Stdin: strings.NewReader(""), Stdout: &out,
		Stderr: &out}
	_, err := drivercmd.Call(context.Background(), Driver(r.name), command, req, nil)
	return err
}

// build starts a build of the driver, which a fake runtime ends at its first
// failure, and returns its error.
func (r *runtimeTest) build() error {
	r.t.Helper()
	stateFile := filepath.Join(r.t.TempDir(), "x.state")
	_, err := drivercmd.Call(context.Background(), Driver(r.name), drivercmd.CmdRun,
		&drivercmd.Request{Start: &driver.Start{Contract: 1, BuildID: "k3v9x2ab",
			Mode: driver.ModeBuild, GuestOS: "linux", TempDir: r.t.TempDir(),
			StateFile: stateFile, ConfigFile: r.file},
			Streams: drivercmd.Streams{Stderr: &bytes.Buffer{}}},
		&exitHost{exits: make(chan string, 1)})
	// The runtime is the driver's name, so there is no state for reap to read.
	if _, serr := os.Stat(stateFile); !os.IsNotExist(serr) {
		r.t.Errorf("the build wrote a state file (%v)", serr)
	}
	return err
}

// writeScript writes an executable shell script.
func writeScript(t *testing.T, path, script string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// installRuntime puts a fake runtime named name on a PATH of its own; it
// gives r to its version query.
func installRuntime(t *testing.T, name string, r reply) {
	t.Helper()
	dir := t.TempDir()
	writeRuntime(t, dir, name, r)
	onlyOnPath(t, dir)
}

// logEveryRuntime puts all three runtimes on a PATH of their own, each a script
// that appends its name and arguments to the returned file and then runs body.
func logEveryRuntime(t *testing.T, body string) (calls string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake runtimes are POSIX shell scripts")
	}
	dir, calls := t.TempDir(), filepath.Join(t.TempDir(), "calls")
	for _, name := range Names {
		writeScript(t, filepath.Join(dir, name),
			fmt.Sprintf("#!/bin/sh\necho %s \"$*\" >> '%s'\n%s\n", name, calls, body))
	}
	onlyOnPath(t, dir)
	return calls
}

// ran are the names of the runtimes the log says ran, in Names' order.
func ran(t *testing.T, calls string) string {
	t.Helper()
	data, _ := os.ReadFile(calls)
	var out []string
	for _, name := range Names {
		if strings.Contains("\n"+string(data), "\n"+name+" ") {
			out = append(out, name)
		}
	}
	return strings.Join(out, " ")
}

// Each driver runs its own runtime and no other, in every command, with all
// three installed: those that work, and those that give nothing or fail, where
// another would be the one to turn to.
func TestEachDriverRunsItsOwnRuntime(t *testing.T) {
	commands := append(runtimeCommands[1:len(runtimeCommands):len(runtimeCommands)],
		struct {
			name string
			call func(r *runtimeTest) error
		}{"a build", (*runtimeTest).build})
	for _, name := range Names {
		for _, body := range []string{"echo 27.3.1", "exit 1"} {
			for _, command := range commands {
				t.Run(name+", "+body+", "+command.name, func(t *testing.T) {
					withFinchVM(t, false)
					calls := logEveryRuntime(t, body)
					_ = command.call(newRuntimeTest(t, name))
					if got := ran(t, calls); got != name {
						t.Errorf("ran %q, want %s alone", got, name)
					}
				})
			}
		}
	}
}

// No value of a configuration reaches the choice of the runtime's program: the
// old copy's settings are warden's to refuse, and a driver that is given them
// all the same runs its own runtime (DRV-C5).
func TestRuntimeIsNoSetting(t *testing.T) {
	withFinchVM(t, false)
	calls := logEveryRuntime(t, "echo 27.3.1")
	t.Setenv("WARDEN_CTR_CLI", "docker")
	r := newRuntimeTest(t, "podman")
	r.configure("[runtime]\ncli = \"docker\"\n[driver.container]\ncli = \"docker\"\n" +
		"[driver.podman]\ncli = \"docker\"\n")
	if err := runtimeCommands[1].call(r); err != nil {
		t.Errorf("doctor: %v", err)
	}
	if got := ran(t, calls); got != "podman" {
		t.Errorf("ran %q, want podman alone", got)
	}
}

// A driver whose runtime is not on PATH is refused by the probe of run and by
// doctor, and nothing is run, though the other two are there and up.
func TestRuntimeNotInstalled(t *testing.T) {
	for name, install := range map[string]string{
		"finch":  "install Finch (brew install --cask finch && finch vm init)",
		"podman": "install Podman", "docker": "install Docker"} {
		for _, command := range runtimeCommands[:2] {
			t.Run(name+", "+command.name, func(t *testing.T) {
				calls := logEveryRuntime(t, "echo 27.3.1")
				without, err := lookPath(name)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(without); err != nil {
					t.Fatal(err)
				}
				wantFixable(t, command.call(newRuntimeTest(t, name)),
					"container runtime "+name+" is not installed (not found on PATH)",
					install+", or choose another of finch, podman and docker with --driver")
				if got := ran(t, calls); got != "" {
					t.Errorf("ran %q", got)
				}
			})
		}
	}
}

// A runtime on PATH whose engine is down passes the probe of run, which does not
// ask it. The build's first call to it fails the build, and doctor is blocked,
// both saying how to start it and how to choose another; clean and reap act on
// this runtime alone, so they say only how to start it.
func TestRuntimeWhoseEngineIsDown(t *testing.T) {
	const another = ", or choose another of finch, podman and docker with --driver"
	for name, want := range map[string]struct{ query, start string }{
		"finch": {"finch version",
			"start its VM: finch vm start (or finch vm init the first time)"},
		"podman": {"podman version --format '{{.Server.Version}}'",
			"start its machine: podman machine start (or podman machine init the first time)"},
		"docker": {"docker version --format '{{.Server.Version}}'",
			"start Docker (Docker Desktop, or the docker service)"},
	} {
		t.Run(name, func(t *testing.T) {
			withFinchVM(t, false)
			// podman says on Linux whether it is a client, before it is asked its
			// version (podmanIsRemote).
			logEveryRuntime(t, `case "$1" in info) echo false; exit 0 ;; `+
				`context) echo default unix:///x.sock; exit 0 ;; `+
				`system) printf 'm\tssh://core@127.0.0.1:1/x\ttrue\n'; exit 0 ;; esac; exit 1`)
			r := newRuntimeTest(t, name)
			if err := runtimeCommands[0].call(r); err != nil {
				t.Errorf("the probe = %v; want it to pass without asking the engine", err)
			}
			msg := "container runtime " + name + " is installed but not running (`" +
				want.query + "` failed)"
			wantFixable(t, r.build(), msg, want.start+another+
				"; warden doctor --driver "+name+" checks it")
			wantFixable(t, runtimeCommands[1].call(r), msg, want.start+another)
			for _, command := range runtimeCommands[2:4] {
				wantFixable(t, command.call(r), msg, want.start)
			}
		})
	}
}

// The three drivers differ in their name, their guests' runtime, which describe
// states as the program they need, and finch's start_vm alone.
func TestDescribe(t *testing.T) {
	const page = "https://github.com/buildwarden/buildwarden-driver-container/blob/main/" +
		"docs/guide.md#requirements"
	for _, name := range Names {
		d, err := Driver(name).Description()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(d.Commands, " ") != "run reap doctor clean attach" ||
			!d.Capabilities.Shell || d.Name != name || len(d.Guests) != 1 ||
			d.Guests[0] != "container:linux/"+runtime.GOARCH || len(d.Flags) != 0 {
			t.Errorf("describe %+v", d)
		}
		if d.External == nil || strings.Join(d.External.Executables, " ") != name ||
			d.External.Instructions != page {
			t.Errorf("%s: external %+v, want its own program and %s", name, d.External, page)
		}
		var keys []string
		for _, k := range d.Keys {
			keys = append(keys, k.Key)
			if k.Key == "driver.finch.start_vm" && (k.Type != "boolean" ||
				strings.Join(k.Commands, " ") != "run doctor") {
				t.Errorf("describe's key %+v", k)
			}
		}
		want := "driver." + name + ".relay_image driver.relay_source driver.relay_shapes " +
			"driver.relay_verify"
		if name == "finch" {
			want += " driver.finch.start_vm"
		}
		if got := strings.Join(keys, " "); got != want {
			t.Errorf("%s's keys are %s, want %s", name, got, want)
		}
	}
}

// describe sends a defect's report to this repository's issues, where the
// drivers are developed.
func TestDescribeBugURL(t *testing.T) {
	want := "https://github.com/buildwarden/buildwarden-driver-container/issues/new"
	if got := Driver("podman").Describe.BugURL; got != want {
		t.Errorf("bug_url %q, want %q", got, want)
	}
}

// asFixable is err as a FixableError, or fails the test.
func asFixable(t *testing.T, err error) *driver.FixableError {
	t.Helper()
	var fe *driver.FixableError
	if !errors.As(err, &fe) {
		t.Fatalf("got %v, want a FixableError", err)
	}
	return fe
}
