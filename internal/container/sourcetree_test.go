package container

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/buildwarden/buildwarden/driver"
)

// tree makes a temporary directory with the go.mod files given by their
// directory relative to it, each holding its module line, and returns the
// directory, its symbolic links resolved.
func tree(t *testing.T, mods map[string]string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for dir, module := range mods {
		dir = filepath.Join(root, filepath.FromSlash(dir))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		data := "module " + module + "\n\ngo 1.26.3\n"
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// executableAt makes the driver's executable path exe until the test ends.
func executableAt(t *testing.T, exe string) {
	t.Helper()
	old := executable
	executable = func() (string, error) { return exe, nil }
	t.Cleanup(func() { executable = old })
}

const thisModule = "github.com/buildwarden/buildwarden-driver-container"

// The source tree is the first directory above the driver's executable whose
// go.mod declares this module whole: not buildwarden's, and not a module
// whose path only starts the same.
func TestSourceRootAboveTheExecutable(t *testing.T) {
	for _, tc := range []struct {
		name string
		mods map[string]string
		want string // the root, relative to the tree; "" for none
	}{
		{"the module", map[string]string{".": thisModule}, "."},
		{"buildwarden's module", map[string]string{".": "github.com/buildwarden/buildwarden"},
			""},
		{"a longer path", map[string]string{".": thisModule + "-extra"}, ""},
		{"a longer path inside the module",
			map[string]string{".": thisModule, "src": thisModule + "/extra"}, "."},
		{"buildwarden's inside the module",
			map[string]string{".": thisModule, "src": "github.com/buildwarden/buildwarden"},
			"."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := tree(t, tc.mods)
			executableAt(t, filepath.Join(root, "src", "dist", "warden-driver-container"))
			got, err := sourceRoot()
			switch {
			case tc.want == "" && err == nil:
				t.Fatalf("found %s, want none", got)
			case tc.want != "" && err != nil:
				t.Fatal(err)
			case tc.want != "" && got != filepath.Join(root, tc.want):
				t.Errorf("found %s, want %s", got, filepath.Join(root, tc.want))
			}
		})
	}
}

// A tree in the working directory is never the source: a repository being
// built that declares the module would otherwise be compiled and run on the
// host. Outside any tree the error is a fixable one, exactly as the guide
// gives it, naming the package it was building.
func TestSourceRootIgnoresTheWorkingDirectory(t *testing.T) {
	t.Chdir(tree(t, map[string]string{".": thisModule}))
	exe := filepath.Join(tree(t, nil), "warden-driver-container")
	executableAt(t, exe)
	err := goBuildLinux(relayPackage, filepath.Join(t.TempDir(), "relay"))
	want := "building github.com/buildwarden/buildwarden/cmd/relay from source: " + exe +
		" (version dev) is not inside a buildwarden-driver-container source tree"
	if err == nil || err.Error() != want {
		t.Fatalf("error %v, want %s", err, want)
	}
	var fixable *driver.FixableError
	if !errors.As(err, &fixable) {
		t.Fatalf("error %T, want a FixableError", err)
	}
	wantFix := "run 'make build' in the container driver's source tree " +
		"(buildwarden/buildwarden-driver-container) and use its dist/warden-driver-container"
	if fixable.Fix != wantFix {
		t.Errorf("fix %q, want %q", fixable.Fix, wantFix)
	}
}

// A development build compiles the kit's relay and executor, at the version
// go.mod pins, and this module's holder, each for Linux without cgo, in the
// source tree found above the driver's executable.
func TestDevBuildsFromTheSourceTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake go is a POSIX shell script")
	}
	fakeCLI(t, `"image inspect") exit 1 ;;`)
	root := tree(t, map[string]string{".": thisModule})
	executableAt(t, filepath.Join(root, "dist", "warden-driver-container"))
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "go-calls")
	// The fake records its directory, its environment and its arguments,
	// and writes the file -o names: build -o <out> <package>.
	writeScript(t, filepath.Join(bin, "go"), "#!/bin/sh\necho \"$(pwd) GOOS=$GOOS "+
		"CGO_ENABLED=$CGO_ENABLED $*\" >> '"+log+"'\n: > \"$3\"\n")
	t.Setenv("PATH", bin)
	t.Setenv("GOOS", "windows")
	t.Setenv("CGO_ENABLED", "1")

	b := &build{buildID: "k3v9x2ab", workDir: t.TempDir()}
	if err := b.buildRelayFromSource(); err != nil {
		t.Fatal(err)
	}
	if err := b.buildWardenIO(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.buildHolderImage(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var pkgs []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		f := strings.Fields(line)
		if len(f) != 7 || f[0] != root || f[1] != "GOOS=linux" || f[2] != "CGO_ENABLED=0" ||
			f[3] != "build" || f[4] != "-o" {
			t.Errorf("go was run as %q, want build -o <out> <package> in %s "+
				"with GOOS=linux CGO_ENABLED=0", line, root)
			continue
		}
		pkgs = append(pkgs, f[6])
	}
	want := []string{"github.com/buildwarden/buildwarden/cmd/relay",
		"github.com/buildwarden/buildwarden/cmd/warden-io", "./cmd/warden-pause"}
	if strings.Join(pkgs, " ") != strings.Join(want, " ") {
		t.Errorf("built %q, want %q", pkgs, want)
	}
}
