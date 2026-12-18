package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A case not run passes only when its platform cannot run it by its nature
// or BUILD_LINK_ALLOW_SKIP names it; any other fails. The run exits 1 when a
// case failed, else 0. Each line keeps its verdict.
func TestExitCode(t *testing.T) {
	type c struct {
		id       string
		problems []string
		notRun   string
	}
	pass := c{id: "1"}
	fail := c{id: "4-net-raw", problems: []string{"exit 0, want 1"}}
	noScript := c{id: "1s", notRun: "no script(1) here"}
	noEngine := c{id: "4-engine", notRun: "finch has no remote engine"}
	noIPv6 := c{id: "4-network-ipv6", notRun: "the runtime makes no IPv6 network here"}
	for _, tc := range []struct {
		name     string
		rt, goos string
		allow    string
		cases    []c
		code     int
		lines    []string
	}{
		{"every case passes", "docker", "linux", "", []c{pass, {id: "3"}}, 0,
			[]string{"1 what : pass"}},
		{"one fails", "docker", "linux", "", []c{fail, pass}, 1,
			[]string{"4-net-raw what : fail", "    exit 0, want 1", "1 what : pass"}},
		{"finch skips the remote engine", "finch", "darwin", "", []c{pass, noEngine}, 0,
			[]string{"4-engine what : not run (finch has no remote engine; " +
				"expected with finch)"}},
		{"windows skips the shell cases", "podman", "windows", "", []c{noScript}, 0,
			[]string{"1s what : not run (no script(1) here; expected on windows)"}},
		{"linux without script(1) fails", "podman", "linux", "", []c{noScript}, 1,
			[]string{"1s what : fail", "    not run: no script(1) here, and this " +
				"platform runs it"}},
		{"docker never skips the remote engine", "docker", "darwin", "", []c{noEngine}, 1,
			[]string{"4-engine what : fail"}},
		{"a native host without IPv6 fails", "podman", "linux", "", []c{pass, noIPv6}, 1,
			[]string{"4-network-ipv6 what : fail", "    not run: the runtime makes no " +
				"IPv6 network here, and this platform runs it"}},
		{"CI allows what it names", "docker", "linux", "4-network-ipv6, 1s", []c{noIPv6,
			noScript}, 0, []string{"4-network-ipv6 what : not run (the runtime makes no " +
			"IPv6 network here; allowed by BUILD_LINK_ALLOW_SKIP)",
			"1s what : not run (no script(1) here; allowed by BUILD_LINK_ALLOW_SKIP)"}},
		{"CI allows only what it names", "docker", "linux", "1s", []c{noIPv6, noScript}, 1,
			[]string{"4-network-ipv6 what : fail"}},
		{"an allowed case that runs and fails fails", "docker", "linux", "4-net-raw",
			[]c{fail}, 1, []string{"4-net-raw what : fail"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := os.Create(filepath.Join(t.TempDir(), "results.txt"))
			if err != nil {
				t.Fatal(err)
			}
			allow, err := allowed(tc.allow)
			if err != nil {
				t.Fatal(err)
			}
			r := &run{results: f, rt: tc.rt, goos: tc.goos, allow: allow}
			for _, k := range tc.cases {
				r.report(k.id, "what", k.problems, k.notRun)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			if got := r.exitCode(); got != tc.code {
				t.Errorf("exit %d, want %d", got, tc.code)
			}
			b, err := os.ReadFile(f.Name())
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range tc.lines {
				if !strings.Contains(string(b), l+"\n") {
					t.Errorf("results lack %q:\n%s", l, b)
				}
			}
		})
	}
}

// BUILD_LINK_ALLOW_SKIP naming no case refuses the run, so a typo skips
// nothing silently; an empty one allows nothing.
func TestAllowed(t *testing.T) {
	if _, err := allowed("1s 4-network-ipvsix"); err == nil ||
		!strings.Contains(err.Error(), `names "4-network-ipvsix", which is no case`) {
		t.Errorf("allowed(a typo) = %v; want it refused", err)
	}
	m, err := allowed("")
	if err != nil || len(m) != 0 {
		t.Errorf("allowed(\"\") = %v, %v; want nothing", m, err)
	}
	m, err = allowed(" 1s,2s ")
	if err != nil || !m["1s"] || !m["2s"] || len(m) != 2 {
		t.Errorf("allowed(\" 1s,2s \") = %v, %v; want 1s and 2s", m, err)
	}
}
