package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/buildwarden/buildwarden-driver-container/internal/container"
)

// call runs the program, and leaves the driver's version as it was.
func call(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	before := container.Version
	defer func() { container.Version = before }()
	var out, errs bytes.Buffer
	code = run(args, &out, &errs)
	return code, out.String(), errs.String()
}

// What a release states of each driver on each of its hosts is written out here,
// so that a wrong architecture or program for a host no test runs on is seen.
func TestStatements(t *testing.T) {
	const form = `{
  "name": "%[1]s",
  "version": "1.0.0-dev.1",
  "spec_version": [
    1
  ],
  "host": "%[2]s",
  "guests": [
    "container:linux/%[3]s"
  ],
  "external": {
    "executables": [
      "%[1]s"
    ],
    "instructions": "https://github.com/buildwarden/buildwarden-driver-container/blob/v1.0.0-dev.1/docs/guide.md#requirements"
  }
}
`
	guests := map[string]string{"darwin/amd64": "amd64", "darwin/arm64": "arm64",
		"linux/amd64": "amd64", "linux/arm64": "arm64", "windows/amd64": "amd64"}
	if len(platforms) != len(guests) {
		t.Errorf("a release has files for %v, and this test knows %v", platforms, guests)
	}
	for platform, guest := range guests {
		for _, name := range []string{"finch", "podman", "docker"} {
			want := fmt.Sprintf(form, name, platform, guest)
			code, out, errs := call(t, "-version", "1.0.0-dev.1", name, platform)
			if code != 0 || out != want {
				t.Errorf("%s, %s: exit %d %s\n%s\nwant\n%s", name, platform, code,
					errs, out, want)
			}
		}
	}
}

// A name that is no driver, the file's own among them, and a platform no release
// has a file for have no statement.
func TestRefused(t *testing.T) {
	for want, args := range map[string][]string{
		"no driver is named container":            {"container", "linux/amd64"},
		"no release has a file for windows/arm64": {"docker", "windows/arm64"},
		"usage:": {"docker"},
		"-host":  {"-host", "docker", "linux/amd64"},
	} {
		wantCode := 2
		if strings.HasPrefix(want, "no ") {
			wantCode = 1
		}
		code, out, errs := call(t, args...)
		if code != wantCode || out != "" || !strings.Contains(errs, want) {
			t.Errorf("%q: exit %d %q %s; want exit %d with %q", args, code, out, errs,
				wantCode, want)
		}
	}
}
