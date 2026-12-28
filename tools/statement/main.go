// Command statement prints what the describe of one of the three drivers states
// when it is built for a platform of a release, named as <os>/<arch>:
//
//	statement [-version <version>] <name> <os>/<arch>
//
// A release makes a file's registry entries from the file's own describe where
// it can run the file. The Macs' are built on Linux, which cannot, and their
// entries are made from this (docs/releasing.md); a test in
// cmd/warden-driver-container holds the two to be the same. It exits 0, 1 for a
// name or a platform no release has, and 2 when it is called wrongly.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/buildwarden/buildwarden-driver-container/internal/container"
)

// platforms are the hosts a release has a file for, those docs/guide.md's "From a
// release" names.
var platforms = []string{"darwin/amd64", "darwin/arm64", "linux/amd64", "linux/arm64",
	"windows/amd64"}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("statement", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&container.Version, "version", container.Version,
		"the driver's version, as make build's VERSION")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 2 {
		fmt.Fprintln(stderr, "usage: statement [-version <version>] <name> <os>/<arch>")
		return 2
	}
	name, platform := flags.Arg(0), flags.Arg(1)
	if !slices.Contains(container.Names, name) {
		return refused(stderr, "no driver is named "+name, container.Names)
	}
	if !slices.Contains(platforms, platform) {
		return refused(stderr, "no release has a file for "+platform, platforms)
	}
	goos, goarch, _ := strings.Cut(platform, "/")
	st, err := container.Statement(name, goos, goarch)
	if err != nil {
		fmt.Fprintf(stderr, "statement: %v\n", err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(st); err != nil {
		fmt.Fprintf(stderr, "statement: %v\n", err)
		return 1
	}
	return 0
}

func refused(stderr io.Writer, why string, want []string) int {
	fmt.Fprintf(stderr, "statement: %s: want one of %s\n", why, strings.Join(want, ", "))
	return 1
}
