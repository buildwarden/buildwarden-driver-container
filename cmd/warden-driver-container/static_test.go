package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/buildwarden/buildwarden-driver-container/internal/container"
	driverconformance "github.com/buildwarden/buildwarden/conformance/driver"
	"github.com/buildwarden/buildwarden/driver/drivercmd"
)

// driverPath is this command, built once for the package's tests with the
// toolchain that runs them, with a stand-in for its guest file: without one
// the driver refuses doctor and every probe, and the static tier would see
// that refusal in place of the answers it checks.
var driverPath string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "warden-driver-container-bin-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	name := "warden-driver-container"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	driverPath = filepath.Join(dir, name)
	code := 0
	if out, err := buildDriver(dir); err != nil {
		fmt.Fprintf(os.Stderr, "building the driver: %v\n%s", err, out)
		code = 1
	}
	if code == 0 {
		code = m.Run()
	}
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// buildDriver builds driverPath with the guestfiles tag. The file it embeds
// is a stand-in in dir, which go build's -overlay puts in the place of the one
// make assets writes, so no test needs that one and none changes it.
func buildDriver(dir string) ([]byte, error) {
	guest, err := filepath.Abs(filepath.Join("..", "..", "internal", "container",
		"guestfiles", "warden-io-linux"))
	if err != nil {
		return nil, err
	}
	standIn, overlay := filepath.Join(dir, "warden-io"), filepath.Join(dir, "overlay.json")
	replace, err := json.Marshal(map[string]any{
		"Replace": map[string]string{guest: standIn}})
	if err != nil {
		return nil, err
	}
	for file, data := range map[string][]byte{standIn: []byte("stand-in"),
		overlay: replace} {
		if err := os.WriteFile(file, data, 0o644); err != nil {
			return nil, err
		}
	}
	return exec.Command("go", "build", "-tags", "guestfiles", "-overlay", overlay,
		"-o", driverPath, ".").CombinedOutput()
}

// The driver contract's static tier, at the kit's pin, passes against the file
// under each of its three names, with the driver's container runtime and
// without one. The runtime is a fake that answers at once, never the host's: a
// real engine's answer can be slow on one probe and not the next, and the tier
// compares probes. The suite gives the driver its own environment, so PATH is
// set for the test.
func TestStaticTier(t *testing.T) {
	for _, name := range container.Names {
		file := driverNamed(t, "warden-driver-"+name)
		for with, withRuntime := range map[string]bool{
			"its runtime": true, "no runtime": false} {
			t.Run(name+" with "+with, func(t *testing.T) {
				t.Setenv("PATH", runtimePath(t, name, withRuntime))
				s, err := driverconformance.New(file)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = s.Close() }()
				for _, r := range s.Static() {
					if r.Failure != "" {
						t.Errorf("%s (%s): %s", r.Check,
							strings.Join(r.Requirements, ", "), r.Failure)
					}
				}
			})
		}
	}
}

// The file is a driver by its name alone, so under any other, the name of its
// command included, it refuses every command and says what to name it.
func TestAnotherNameIsRefused(t *testing.T) {
	file := driverNamed(t, "warden-driver-container")
	t.Setenv("PATH", runtimePath(t, "docker", true))
	for _, command := range []string{drivercmd.CmdDescribe, drivercmd.CmdRun,
		drivercmd.CmdReap, drivercmd.CmdDoctor, drivercmd.CmdClean, drivercmd.CmdAttach} {
		out, err := exec.Command(file, command).CombinedOutput()
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 {
			t.Errorf("%s: %v, want exit 1", command, err)
		}
		for _, want := range []string{"is the driver finch, podman or docker, by its name",
			"name it warden-driver-finch", "warden-driver-podman", "warden-driver-docker"} {
			if !strings.Contains(string(out), want) {
				t.Errorf("%s: %q does not say %q", command, out, want)
			}
		}
	}
}

// driverNamed is a copy of the driver's file under another name, as make build
// makes the three; a link would need a privilege on Windows.
func driverNamed(t *testing.T, name string) string {
	t.Helper()
	return copyNamed(t, driverPath, name)
}

// copyNamed is a copy of the program from under the name name, .exe on Windows.
func copyNamed(t *testing.T, from, name string) string {
	t.Helper()
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	file := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(file, data, 0o755); err != nil {
		t.Fatal(err)
	}
	return file
}

// runtimePath is a PATH that holds a fake of each runtime when withRuntime is
// set, and none otherwise. The driver's own prints a server version to its
// version query, a running VM to finch's, and nothing to any other call, so
// listings are empty and nothing is created; the other two fail, so a driver
// that asked one of them would not pass. On Windows a PATH with the fakes adds
// the directory a batch file's interpreter is run from, System32, which can hold
// the host's own docker.exe: the fakes are first on PATH, which Windows searches
// a directory at a time, so no real runtime is reached. Without a runtime,
// nothing is run and the PATH is the empty directory alone, on any host.
func runtimePath(t *testing.T, name string, withRuntime bool) string {
	t.Helper()
	dir := t.TempDir()
	if !withRuntime {
		return dir
	}
	for _, rt := range container.Names {
		file := filepath.Join(dir, rt)
		switch {
		case runtime.GOOS == "windows" && rt == name:
			writeFake(t, file+".cmd", "@echo off\r\n"+
				"if \"%~1\"==\"version\" echo 27.3.1\r\n"+
				"if \"%~1\"==\"vm\" echo Running\r\nexit 0\r\n")
		case runtime.GOOS == "windows":
			writeFake(t, file+".cmd", "@echo off\r\nexit 1\r\n")
		case rt == name:
			writeFake(t, file, "#!/bin/sh\n[ \"$1\" = version ] && echo 27.3.1\n"+
				"[ \"$1\" = vm ] && echo Running\nexit 0\n")
		default:
			writeFake(t, file, "#!/bin/sh\nexit 1\n")
		}
	}
	if runtime.GOOS != "windows" {
		return dir
	}
	return dir + string(os.PathListSeparator) +
		filepath.Join(os.Getenv("SystemRoot"), "System32")
}

// writeFake writes an executable fake runtime.
func writeFake(t *testing.T, file, script string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}
