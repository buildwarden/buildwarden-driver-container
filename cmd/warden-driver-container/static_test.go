package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	driverconformance "github.com/buildwarden/buildwarden/conformance/driver"
)

// driverPath is this command, built once for the package's tests with the
// toolchain that runs them.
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
	cmd := exec.Command("go", "build", "-o", driverPath, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "building the driver: %v\n%s", err, out)
		code = 1
	}
	if code == 0 {
		code = m.Run()
	}
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// The driver contract's static tier, at the kit's pin, passes against the
// driver with a container runtime and without one. The runtime is a fake
// that answers at once, never the host's: a real engine's answer can be slow
// on one probe and not the next, and the tier compares probes. The suite
// gives the driver its own environment, so PATH is set for the test.
func TestStaticTier(t *testing.T) {
	for name, withRuntime := range map[string]bool{
		"a runtime that answers": true, "no runtime": false} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("PATH", runtimePath(t, withRuntime))
			s, err := driverconformance.New(driverPath)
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

// runtimePath is a PATH that holds a fake docker when withRuntime is set,
// and no other runtime the driver can use. The fake prints a server version
// to its version query and nothing to any other call, so listings are
// empty and nothing is created. On Windows a PATH with the fake adds the
// directory a batch file's interpreter is run from, System32, which can
// hold the host's own docker.exe: the fakes are first on PATH, which Windows
// searches a directory at a time, and finch and podman, which detection
// would ask before docker or after it, are fakes that fail, so no real
// runtime is reached. Without a runtime, nothing is run and the PATH is the
// empty directory alone, on any host.
func runtimePath(t *testing.T, withRuntime bool) string {
	t.Helper()
	dir := t.TempDir()
	if !withRuntime {
		return dir
	}
	file, script := filepath.Join(dir, "docker"),
		"#!/bin/sh\n[ \"$1\" = version ] && echo 27.3.1\nexit 0\n"
	if runtime.GOOS != "windows" {
		writeFake(t, file, script)
		return dir
	}
	writeFake(t, file+".cmd",
		"@echo off\r\nif \"%~1\"==\"version\" echo 27.3.1\r\nexit 0\r\n")
	for _, name := range []string{"finch", "podman"} {
		writeFake(t, filepath.Join(dir, name+".cmd"), "@echo off\r\nexit 1\r\n")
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
