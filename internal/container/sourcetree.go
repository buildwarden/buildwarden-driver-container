package container

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/buildwarden/buildwarden/driver"
)

// The packages a development build cross-compiles (goBuildLinux): the relay
// and the executor are the kit's, at the version go.mod pins, and the
// holder's program is this module's.
const (
	relayPackage    = "github.com/buildwarden/buildwarden/cmd/relay"
	executorPackage = "github.com/buildwarden/buildwarden/cmd/warden-io"
	holderPackage   = "./cmd/warden-pause"
)

// moduleDecl is the line of go.mod that declares this module.
const moduleDecl = "module github.com/buildwarden/buildwarden-driver-container"

// executable is the driver's own executable; tests replace it.
var executable = os.Executable

// sourceRoot finds the container driver's source tree that the driver itself
// is in: the first directory, walking up from the driver executable's, whose
// go.mod holds the line moduleDecl whole. The working directory is not looked
// at: a repository being built that declares the module is not the driver's
// source, and go build in it would run its code on the host. A module whose
// path only starts the same, or buildwarden's, does not match. The kit's
// driver.ModuleRoot finds buildwarden's tree the same way.
func sourceRoot() (string, error) {
	exe, err := executable()
	if err != nil {
		return "", fmt.Errorf("finding the driver's executable: %w", err)
	}
	for dir := filepath.Dir(exe); ; dir = filepath.Dir(dir) {
		if declaresModule(filepath.Join(dir, "go.mod")) {
			return dir, nil
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	return "", driver.Fixable("run 'make build' in the container driver's source tree "+
		"(buildwarden/buildwarden-driver-container) and use its "+
		"dist/warden-driver-container",
		"%s (version %s) is not inside a buildwarden-driver-container source tree",
		exe, driver.WardenVersion)
}

// declaresModule reports whether the go.mod at path has moduleDecl, matched
// whole.
func declaresModule(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == moduleDecl {
			return true
		}
	}
	return false
}
