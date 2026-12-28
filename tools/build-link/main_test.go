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

// The shell's line goes in only once the shell shows its prompt, after
// warden drops into it: before, macOS echoes it and the shell never reads it.
func TestShellReady(t *testing.T) {
	const drop = "[warden] Dropping into shell (exit to tear down)...\r\n"
	for _, tc := range []struct {
		name string
		out  string
		want bool
	}{
		{"nothing yet", "", false},
		{"warden still setting up", "[warden] Building image...\r\n", false},
		{"dropped, no prompt yet", drop, false},
		{"busybox's prompt and cursor query", drop + "/work # \x1b[6n", true},
		{"a plain root prompt", drop + "/work # ", true},
		{"a user's prompt", drop + "~ $ ", true},
		{"a prompt before warden drops into the shell", "/work # " + drop, false},
		{"a prompt not last", drop + "/work # echo\r\n", false},
		{"a later drop resets", drop + "/work # " + drop, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := shellReady(tc.out); got != tc.want {
				t.Errorf("shellReady(%q) = %v, want %v", tc.out, got, tc.want)
			}
		})
	}
}

// shellOutput keeps every write, and its ready closes once, when the prompt
// arrives, however the output is split.
func TestShellOutput(t *testing.T) {
	o := newShellOutput()
	for _, w := range []string{"[warden] Dropping into ", "shell (exit to tear down)",
		"...\r\n/work"} {
		if _, err := o.Write([]byte(w)); err != nil {
			t.Fatal(err)
		}
		select {
		case <-o.ready:
			t.Fatalf("ready after %q", w)
		default:
		}
	}
	for _, w := range []string{" # ", "\x1b[6n", "echo\r\n", "/work # "} {
		if _, err := o.Write([]byte(w)); err != nil {
			t.Fatal(err)
		}
		select {
		case <-o.ready:
		default:
			t.Fatalf("not ready after %q", w)
		}
	}
	want := "[warden] Dropping into shell (exit to tear down)...\r\n/work # " +
		"\x1b[6necho\r\n/work # "
	if got := string(o.bytes()); got != want {
		t.Errorf("output %q, want %q", got, want)
	}
}

// The cases run the driver whose runtime they are for, so a run that names none,
// or the old container driver, stops and says what to set.
func TestRuntimeIsRequired(t *testing.T) {
	old := *rtFlag
	t.Cleanup(func() { *rtFlag = old })
	for _, rt := range []string{"", "container", "nerdctl"} {
		*rtFlag = rt
		_, err := setup()
		if err == nil || !strings.Contains(err.Error(), "none of finch, podman, docker") ||
			!strings.Contains(err.Error(), "set RUNTIME") {
			t.Errorf("-runtime %q: %v", rt, err)
		}
	}
}
