package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/buildwarden/buildwarden-driver-container/internal/container"
	"github.com/buildwarden/buildwarden/driver/drivercmd"
)

// What a release gives make build, in the forms its workflow has.
var releaseOf = map[string]string{
	"VERSION":      "1.0.0-dev.1",
	"HOLDER_IMAGE": "ghcr.io/buildwarden/holder@sha256:" + strings.Repeat("1a", 32),
	"NETNS_IMAGE":  "ghcr.io/buildwarden/netns@sha256:" + strings.Repeat("2b", 32),
}

// linkerFlags are make build's for a release, as the Makefile has them, with the
// release's values.
func linkerFlags(t *testing.T) string {
	t.Helper()
	makefile, err := os.ReadFile(filepath.Join("..", "..", "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	const pkg = "github.com/buildwarden/buildwarden-driver-container/internal/container"
	if !strings.Contains(string(makefile), "CONTAINER := "+pkg) {
		t.Fatalf("the Makefile's CONTAINER is not %s", pkg)
	}
	var flags []string
	for name, value := range releaseOf {
		_, after, ok := strings.Cut(string(makefile), "$(CONTAINER).")
		for ok && !strings.HasPrefix(after[strings.Index(after, "=")+1:], "$("+name+")") {
			_, after, ok = strings.Cut(after, "$(CONTAINER).")
		}
		if !ok {
			t.Fatalf("the Makefile gives $(%s) to no variable of the driver", name)
		}
		flags = append(flags, "-X "+pkg+"."+after[:strings.Index(after, "=")]+"="+value)
	}
	return strings.Join(flags, " ")
}

// releasedDriver is the driver's file built with linkerFlags, for this host.
func releasedDriver(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "released")
	if out, err := exec.Command("go", "build", "-ldflags", linkerFlags(t), "-o",
		file, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v %s", err, out)
	}
	return file
}

// The file built for this host states, in the describe of each of its three
// names, what its source says it states for this host's platform, as a dev build
// and as a release's. A release's entries for the Macs are made on Linux from the
// source alone, so this test on a Mac is what holds them to the file.
func TestDescribeIsTheSourcesStatement(t *testing.T) {
	released := releasedDriver(t)
	before := container.Version
	t.Cleanup(func() { container.Version = before })
	for _, tc := range []struct{ file, version, ref string }{
		{driverPath, "dev", "main"},
		{released, releaseOf["VERSION"], "v" + releaseOf["VERSION"]},
	} {
		container.Version = tc.version
		page := "https://github.com/buildwarden/buildwarden-driver-container/blob/" +
			tc.ref + "/docs/guide.md#requirements"
		for _, name := range container.Names {
			out, err := exec.Command(copyNamed(t, tc.file, "warden-driver-"+name),
				"describe").Output()
			if err != nil {
				t.Fatal(err)
			}
			var described drivercmd.Statement
			if err := json.Unmarshal(out, &described); err != nil {
				t.Fatal(err)
			}
			stated, err := container.Statement(name, runtime.GOOS, runtime.GOARCH)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(&described, stated) {
				t.Errorf("%s %s: describe states %+v, its source %+v", name, tc.version,
					described, stated)
			}
			if described.Name != name || described.Version != tc.version ||
				described.External.Instructions != page {
				t.Errorf("describe states %s %s with %s, want %s %s with %s",
					described.Name, described.Version, described.External.Instructions,
					name, tc.version, page)
			}
		}
	}
}

// A release's driver holds the names of both helper images. The linker says
// nothing of a variable it does not find, and a driver without the names would
// look for a source tree on the user's machine.
func TestReleaseNamesItsImages(t *testing.T) {
	data, err := os.ReadFile(releasedDriver(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, image := range []string{releaseOf["HOLDER_IMAGE"], releaseOf["NETNS_IMAGE"]} {
		if !bytes.Contains(data, []byte(image)) {
			t.Errorf("the driver does not hold %s", image)
		}
	}
}

// make build takes a release's three values together or not at all, and stops
// before it removes the drivers that are there.
func TestMakeBuildTakesAllOrNone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("make -n prints the recipes only where sh is make's shell")
	}
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("no make on this host")
	}
	for args, ok := range map[string]bool{
		"":                                 true,
		"VERSION HOLDER_IMAGE NETNS_IMAGE": true,
		"VERSION":                          false,
		"HOLDER_IMAGE NETNS_IMAGE":         false,
		"VERSION HOLDER_IMAGE":             false,
	} {
		cmd := exec.Command("make", "-n", "-C", filepath.Join("..", ".."), "build")
		for _, name := range strings.Fields(args) {
			cmd.Args = append(cmd.Args, name+"="+releaseOf[name])
		}
		out, err := cmd.CombinedOutput()
		if (err == nil) != ok || !ok && !strings.Contains(string(out),
			"give VERSION, HOLDER_IMAGE and NETNS_IMAGE together, or none") {
			t.Errorf("make build with %q: %v\n%s", args, err, out)
		}
	}
}
