package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A case not run is neither a pass nor a fail: the run exits 3 when no case
// failed and one was not run, 1 when one failed, and 0 only when every case
// passed. Each line keeps its verdict.
func TestExitCode(t *testing.T) {
	type c struct {
		problems []string
		notRun   string
	}
	pass, fail, notRun := c{}, c{problems: []string{"exit 0, want 1"}}, c{notRun: "no script(1) here"}
	for _, tc := range []struct {
		name  string
		cases []c
		code  int
		lines []string
	}{
		{"every case passes", []c{pass, pass}, 0, []string{"x0 what : pass", "x1 what : pass"}},
		{"one not run", []c{pass, notRun}, 3,
			[]string{"x0 what : pass", "x1 what : not run (no script(1) here)"}},
		{"one fails", []c{fail, pass}, 1, []string{"x0 what : fail", "    exit 0, want 1"}},
		{"one fails, one not run", []c{notRun, fail}, 1,
			[]string{"x0 what : not run (no script(1) here)", "x1 what : fail"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := os.Create(filepath.Join(t.TempDir(), "results.txt"))
			if err != nil {
				t.Fatal(err)
			}
			r := &run{results: f}
			for i, k := range tc.cases {
				r.report("x"+string(rune('0'+i)), "what", k.problems, k.notRun)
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
