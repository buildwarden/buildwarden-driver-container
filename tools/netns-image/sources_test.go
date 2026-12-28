//go:build !windows

// Package netnsimage holds the source of what is in the network isolation image
// and the two scripts a release runs over it, on Linux; its tests check the
// lists against each other and run the scripts with stand-ins. Nothing here
// runs on Windows.
package netnsimage

import (
	"crypto/sha512"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func write(t *testing.T, path, data string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
}

// recipe is one of the file sources: what built packages, or a library linked
// into one, its upstream files' lines and its licence texts.
type recipe struct {
	kind, name, version, commit, licenses string
	files                                 [][2]string // the SHA-512 and the URL
	texts                                 []string
}

func recipes(t *testing.T) []recipe {
	t.Helper()
	var out []recipe
	for _, line := range strings.Split(read(t, "sources"), "\n") {
		f := strings.Fields(line)
		switch {
		case len(f) == 0 || strings.HasPrefix(line, "#"):
		case (f[0] == "recipe" || f[0] == "linked") && len(f) >= 5:
			out = append(out, recipe{kind: f[0], name: f[1], version: f[2], commit: f[3],
				licenses: strings.Join(f[4:], " ")})
		case f[0] == "file" && len(f) == 3 && len(out) > 0:
			r := &out[len(out)-1]
			r.files = append(r.files, [2]string{f[1], f[2]})
		case f[0] == "license" && len(f) == 2 && len(out) > 0 &&
			len(out[len(out)-1].files) > 0:
			r := &out[len(out)-1]
			r.texts = append(r.texts, f[1])
		default:
			t.Errorf("sources: a line of no form: %q", line)
		}
	}
	return out
}

// The offer every release makes names each recipe pinned, with its version, its
// licences and its files, and nothing else as source; and each recipe has a
// whole commit, an upstream file of Alpine's own copies with a SHA-512, and a
// licence text, but for the few of which the file sources says otherwise.
func TestSourcesAreOffered(t *testing.T) {
	const files = "https://distfiles.alpinelinux.org/distfiles/v3.22/"
	image := read(t, filepath.Join("..", "..", "internal", "container", "images",
		"netns.Containerfile"))
	if !strings.Contains(image, "FROM docker.io/library/alpine:3.22@sha256:") {
		t.Errorf("the image is not on Alpine 3.22, whose files sources and the offer name")
	}
	offer := read(t, "source-offer.txt")
	noFile := map[string]bool{"alpine-keys": true, "alpine-base": true}
	noText := map[string]bool{"alpine-keys": true, "alpine-base": true,
		"alpine-baselayout": true, "ca-certificates": true}
	seen, links := map[string]bool{}, 0
	for _, r := range recipes(t) {
		if seen[r.name] {
			t.Errorf("sources has %s twice", r.name)
		}
		seen[r.name] = true
		if !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(r.commit) ||
			(len(r.files) == 0) != noFile[r.name] || (len(r.texts) == 0) != noText[r.name] {
			t.Errorf("sources: %+v lacks a whole commit, a file or a licence text, or has "+
				"one that sources says it has not", r)
		}
		wants := []string{fmt.Sprintf(
			"\n- %s %s, %s: https://github.com/alpinelinux/aports/tree/%s/main/%s\n",
			r.name, r.version, r.licenses, r.commit, r.name)}
		for _, f := range r.files {
			if !regexp.MustCompile(`^[0-9a-f]{128}$`).MatchString(f[0]) ||
				!strings.HasPrefix(f[1], files) {
				t.Errorf("sources: the file %v lacks a SHA-512 or is not under %s", f, files)
			}
			wants = append(wants, "\n- "+f[1]+" (sha512 "+f[0]+")\n")
		}
		links += len(wants)
		for _, want := range wants {
			if !strings.Contains(offer, want) {
				t.Errorf("source-offer.txt lacks %q", want)
			}
		}
	}
	// Besides the source, the offer links five licences and where to ask.
	if n := strings.Count(offer, "\n- "); n != links+6 {
		t.Errorf("source-offer.txt has %d links, want %d of the source and 6 more", n, links)
	}
	// The offer sends the reader to the archive by the name release.yml gives it.
	const archive = "warden-driver-container-sources.tar"
	if !strings.Contains(offer, " the release itself, "+archive+".\n") ||
		!strings.Contains(read(t, "../../.github/workflows/release.yml"), " -cf "+archive+" ") {
		t.Errorf("source-offer.txt and release.yml do not both name the archive %s", archive)
	}
}

// installed is a package database as apk writes it, with one record for each of
// packages, "<package> <version> <origin> <commit>".
func installed(packages ...string) string {
	var b strings.Builder
	for _, p := range packages {
		f := strings.Fields(p)
		fmt.Fprintf(&b, "C:Q1x=\nP:%s\nV:%s\nA:x86_64\nT:a text, V:9\no:%s\nc:%s\nF:etc\nR:x\n\n",
			f[0], f[1], f[2], f[3])
	}
	return b.String()
}

// check-packages.sh passes an image whose packages are those pinned, two of one
// recipe included, and a library linked into one is not looked for; it stops,
// naming the package, at any that is newer, of another commit, missing or
// not pinned, in either architecture's image, and at a database with none.
func TestCheckPackages(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "check-packages.sh")
	write(t, script, read(t, "check-packages.sh"), 0o755)
	write(t, filepath.Join(dir, "sources"), "# a comment\nrecipe a 1-r0 aaaa MIT\n"+
		"file 00 https://example.com/a\nrecipe b 2-r1 bbbb MIT AND GPL-2.0-only\n"+
		"linked c 3-r0 cccc ISC\n", 0o600)
	good := []string{"b 2-r1 b bbbb", "a 1-r0 a aaaa", "a-libs 1-r0 a aaaa"}
	run := func(databases ...string) (string, error) {
		args := []string{script}
		for i, d := range databases {
			file := filepath.Join(dir, fmt.Sprint("installed-", i))
			write(t, file, d, 0o600)
			args = append(args, file)
		}
		out, err := exec.Command("sh", args...).CombinedOutput()
		return string(out), err
	}
	if out, err := run(installed(good...), installed(good...)); err != nil {
		t.Errorf("the pinned packages: %v %s", err, out)
	}
	for want, packages := range map[string][]string{
		"> b 2-r2 bbbb": {"b 2-r2 b bbbb", good[1], good[2]},
		"> b 2-r1 dddd": {"b 2-r1 b dddd", good[1], good[2]},
		"< b 2-r1 bbbb": {good[1], good[2]},
		"> c 3-r0 cccc": append([]string{"c 3-r0 c cccc"}, good...),
		"< a 1-r0 aaaa": {},
	} {
		out, err := run(installed(good...), installed(packages...))
		if err == nil || !strings.Contains(out, want+"\n") ||
			!strings.Contains(out, "is not of the packages") {
			t.Errorf("%v: %v, want a stop with %q:\n%s", packages, err, want, out)
		}
	}
	if out, err := run(); err == nil || !strings.Contains(out, "Usage:") {
		t.Errorf("no database: %v %s", err, out)
	}
}

// fetch-sources.sh keeps each recipe's whole directory, its upstream files and
// its licence texts, and downloads nothing it has; and it stops, saying which,
// at a file with another content, at a sum or a version the recipe does not
// give, and at sources that do not answer, all of which it names. Local files stand in for the
// network: git's configuration maps the address of aports to a repository
// here, and curl is a script.
func TestFetchSources(t *testing.T) {
	dir := t.TempDir()
	run := func(name string, args ...string) string {
		t.Helper()
		out, err := exec.Command(name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v %s", name, args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	upstream := filepath.Join(dir, "upstream")
	write(t, filepath.Join(upstream, "lib-1.2", "COPYING"), "the terms\n", 0o600)
	write(t, filepath.Join(upstream, "lib-1.2", "legal", "NOTE"), "a note\n", 0o600)
	tarball := filepath.Join(upstream, "lib-1.2.tar.gz")
	run("tar", "-czf", tarball, "-C", upstream, "lib-1.2")
	data, err := os.ReadFile(tarball)
	if err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", sha512.Sum512(data))

	aports := filepath.Join(dir, "aports")
	write(t, filepath.Join(aports, "main", "lib", "APKBUILD"),
		"pkgver=1.2\npkgrel=3\nsha512sums=\"\n"+sum+"  lib-1.2.tar.gz\n\"\n", 0o600)
	write(t, filepath.Join(aports, "main", "lib", "fix.patch"), "a patch\n", 0o600)
	run("git", "init", "-q", aports)
	run("git", "-C", aports, "config", "uploadpack.allowFilter", "true")
	run("git", "-C", aports, "add", ".")
	run("git", "-C", aports, "-c", "user.name=t", "-c", "user.email=t", "-c",
		"commit.gpgsign=false", "commit", "-q", "-m", "lib")
	commit := run("git", "-C", aports, "rev-parse", "HEAD")

	bin := filepath.Join(dir, "bin")
	write(t, filepath.Join(bin, "curl"), `#!/bin/sh
while [ $# -gt 1 ]; do
    if [ "$1" = -o ]; then out="$2"; fi
    shift
done
echo "fetched $1"
cp "$UPSTREAM/${1##*/}" "$out"
`, 0o755)
	script := filepath.Join(dir, "tools", "fetch-sources.sh")
	write(t, script, read(t, "fetch-sources.sh"), 0o755)
	const url = "https://example.com/lib-1.2.tar.gz"
	fetch := func(out string, lines ...string) (string, error) {
		write(t, filepath.Join(dir, "tools", "sources"), "# a comment\n\n"+
			strings.Join(lines, "\n")+"\n", 0o600)
		c := exec.Command("sh", script, out)
		c.Env = append(os.Environ(), "UPSTREAM="+upstream,
			"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
			"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=url.file://"+aports+".insteadOf",
			"GIT_CONFIG_VALUE_0=https://github.com/alpinelinux/aports")
		said, err := c.CombinedOutput()
		return string(said), err
	}

	recipe := "linked lib 1.2-r3 " + commit + " MIT AND ISC"
	good := []string{recipe, "file " + sum + " " + url, "license lib-1.2/COPYING",
		"license lib-1.2/legal/NOTE"}
	out := filepath.Join(dir, "out")
	if said, err := fetch(out, good...); err != nil {
		t.Fatalf("%v %s", err, said)
	}
	for name, want := range map[string]string{
		"lib-1.2-r3/recipe/fix.patch": "a patch\n",
		"lib-1.2-r3/lib-1.2.tar.gz":   string(data),
		"licenses/lib-COPYING":        "the terms\n",
		"licenses/lib-legal-NOTE":     "a note\n",
	} {
		if got := read(t, filepath.Join(out, filepath.FromSlash(name))); got != want {
			t.Errorf("%s has %d bytes, want %d", name, len(got), len(want))
		}
	}
	if said, err := fetch(out, good...); err != nil || strings.Contains(said, "fetched") {
		t.Errorf("a second run downloads again, or fails: %v %s", err, said)
	}
	write(t, filepath.Join(out, "lib-1.2-r3", "lib-1.2.tar.gz"), "another", 0o600)
	if said, err := fetch(out, good...); err == nil ||
		!strings.Contains(said, "is not the file tools/netns-image/sources pins") {
		t.Errorf("another content: %v %s", err, said)
	}
	for want, lines := range map[string][]string{
		"builds another version of lib than 1.2-r4": {strings.Replace(recipe, "-r3", "-r4", 1)},
		"does not give the commit": {strings.Replace(recipe, commit,
			strings.Repeat("0", 40), 1)},
		"does not give the sum pinned":                         {recipe, "file " + strings.Repeat("0", 128) + " " + url},
		"https://example.com/gone.tar.gz cannot be downloaded": {recipe, "file " + sum + " https://example.com/gone.tar.gz"},
		// The last of two that are gone, so the first did not end the run.
		"https://example.com/gone-too.tar.gz cannot be downloaded": {recipe, "file " + sum + " https://example.com/gone.tar.gz",
			"license lib-1.2/COPYING", "file " + sum + " https://example.com/gone-too.tar.gz"},
		"has no lib-1.2/LICENSE":        {recipe, "file " + sum + " " + url, "license lib-1.2/LICENSE"},
		"a line that starts with files": {"files x"},
	} {
		if said, err := fetch(filepath.Join(t.TempDir(), "out"), lines...); err == nil ||
			!strings.Contains(said, want) || strings.Contains(said, "Every pinned") {
			t.Errorf("%v, want a stop with %q:\n%s", err, want, said)
		}
	}
}
