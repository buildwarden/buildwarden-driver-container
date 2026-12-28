// Command build-link is make build-link: the container driver's proof of the
// build link (DRV-83, cases 1 to 4; docs/guide.md, "The build link"), run
// natively on a host with its runtime. It drives dist/warden with the
// driver of the runtime -runtime names beside it, gives each build the probe
// (./probe) as a context file, and judges what the probe prints. Case 4
// runs a second pair, the driver built with the tag buildlinkfault beside
// warden, under dist/build-link-fault, one fault (WARDEN_BUILDLINK_FAULT) per build.
//
// It prints one line per case, "<case id> <what> : pass|fail|not run (<why>;
// <why it may be skipped>)", writes each case's commands, exit codes and
// output under -out, and exits 0 when no case failed, 1 when a case failed,
// and 2 when it could not start.
// A case it cannot run here is "not run", a pass, only when this platform
// cannot run it by its nature (expectedSkip) or BUILD_LINK_ALLOW_SKIP names
// it, as CI's job does for its own; any other case not run fails, with the
// reason (a native host that lacks what a case needs).
package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/buildwarden/buildwarden-driver-container/internal/container"
)

var (
	rtFlag = flag.String("runtime", "", "the driver to run, which is its runtime: "+
		strings.Join(container.Names, ", "))
	outFlag = flag.String("out", "", "the evidence directory "+
		"(default dist/build-link/<UTC time>)")
	imagesFlag = flag.String("images", "public.ecr.aws/docker/library", "where the "+
		"builds' base images are pulled from: Docker Hub's official images, or a copy")
)

// allowSkip is the variable naming the cases a run may skip: CI's job sets
// it for the cases its runner cannot run; a native session never does.
const allowSkip = "BUILD_LINK_ALLOW_SKIP"

// exe is the host's executable suffix.
var exe = map[bool]string{true: ".exe"}[runtime.GOOS == "windows"]

// run is one evidence directory and the results so far.
type run struct {
	out     string
	rt      string
	warden  string          // dist/warden
	fault   string          // dist/build-link-fault/warden
	ctx     string          // the build context: the probe, and a Containerfile per build
	goos    string          // the host's system
	allow   map[string]bool // the cases allowSkip names
	failed  bool            // a case failed
	results *os.File
}

func main() {
	flag.Parse()
	r, err := setup()
	if err != nil {
		fmt.Fprintln(os.Stderr, "build-link:", err)
		os.Exit(2)
	}
	r.caseDoctor()
	r.case1()
	r.case2()
	r.case3()
	r.case4()
	r.results.Close() //nolint:errcheck
	fmt.Printf("evidence: %s\n", r.out)
	os.Exit(r.exitCode())
}

// exitCode is 1 when a case failed, else 0: a case not run has either
// passed, skipped as allowed, or failed.
func (r *run) exitCode() int {
	if r.failed {
		return 1
	}
	return 0
}

// expectedSkip says why the platform cannot run case id by its nature, so
// that it passes not run (Jeff, q3), or is "": finch has no remote engine,
// and Windows has no script(1) for the shell-mode cases.
func expectedSkip(id, rt, goos string) string {
	switch {
	case rt == "finch" && id == "4-engine":
		return "expected with finch"
	case goos == "windows" && (id == "1s" || id == "2s"):
		return "expected on windows"
	}
	return ""
}

// caseIDs are every case this program runs, in order.
func caseIDs() []string {
	ids := []string{"doctor", "1", "1s", "2", "2s", "3"}
	for _, f := range faults {
		ids = append(ids, "4-"+f.fault)
	}
	return append(ids, "4-engine")
}

// allowed reads allowSkip's value: case ids, separated by spaces or commas.
// One that names no case is refused, so that a typo skips nothing silently.
func allowed(v string) (map[string]bool, error) {
	ids := caseIDs()
	m := map[string]bool{}
	for _, id := range strings.FieldsFunc(v, func(c rune) bool {
		return c == ',' || unicode.IsSpace(c)
	}) {
		if !slices.Contains(ids, id) {
			return nil, fmt.Errorf("%s names %q, which is no case; the cases are %s",
				allowSkip, id, strings.Join(ids, " "))
		}
		m[id] = true
	}
	return m, nil
}

// setup checks that a runtime is named and that warden finds this tree's
// driver of it, and builds the probe and the fault driver.
func setup() (*run, error) {
	rt := *rtFlag
	if !slices.Contains(container.Names, rt) {
		return nil, fmt.Errorf("-runtime %q is none of %s: with make build-link, set "+
			"RUNTIME", rt, strings.Join(container.Names, ", "))
	}
	name := "warden-driver-" + rt
	if p, err := exec.LookPath(name); err == nil {
		return nil, fmt.Errorf("%s is on PATH, and warden would run it: remove its "+
			"directory from PATH", p)
	}
	out := *outFlag
	if out == "" {
		stamp := time.Now().UTC().Format("20060102T150405Z")
		out = filepath.Join("dist", "build-link", stamp)
	}
	allow, err := allowed(os.Getenv(allowSkip))
	if err != nil {
		return nil, err
	}
	r := &run{out: out, rt: rt, warden: filepath.Join("dist", "warden"+exe),
		fault: filepath.Join("dist", "build-link-fault", "warden"+exe),
		ctx:   filepath.Join(out, "context"), goos: runtime.GOOS, allow: allow}
	driver := filepath.Join("dist", name+exe)
	for _, f := range []string{r.warden, driver} {
		if _, err := os.Stat(f); err != nil {
			return nil, fmt.Errorf("%s: run make build and make warden first", f)
		}
	}
	if err := os.MkdirAll(r.ctx, 0o755); err != nil {
		return nil, err
	}
	if r.results, err = os.Create(filepath.Join(out, "results.txt")); err != nil {
		return nil, err
	}
	steps := [][]string{
		{"go", "build", "-o", filepath.Join(r.ctx, "probe"), "./tools/build-link/probe"},
		{"go", "build", "-tags", "guestfiles,buildlinkfault", "-o",
			filepath.Join(filepath.Dir(r.fault), name+exe),
			"./cmd/warden-driver-container"},
	}
	for i, s := range steps {
		cmd := exec.Command(s[0], s[1:]...)
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		if i == 0 {
			cmd.Env = append(os.Environ(), "GOOS=linux", "CGO_ENABLED=0")
		}
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("%s: %w", strings.Join(s, " "), err)
		}
	}
	if err := copyFile(r.warden, r.fault); err != nil {
		return nil, err
	}
	fmt.Fprintf(r.results, "runtime %s on %s/%s\n", r.rt, runtime.GOOS, runtime.GOARCH)
	return r, nil
}

func copyFile(from, to string) error {
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, b, 0o755)
}

// result is one command's outcome.
type result struct {
	code int
	out  string
}

// driverArgs names the driver, as warden's own choice is a virtual machine where
// one fits, and otherwise the first runtime installed.
func (r *run) driverArgs() []string { return []string{"--driver", r.rt} }

// command runs bin with args and env added, records it under name in the
// evidence, and returns its exit code and combined output.
func (r *run) command(name string, env []string, bin string, args ...string) result {
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), env...)
	b, err := cmd.CombinedOutput()
	return r.record(name, env, append([]string{bin}, args...), b, err)
}

func (r *run) record(name string, env, argv []string, b []byte, err error) result {
	res := result{out: string(b)}
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee):
		res.code = ee.ExitCode()
	case err != nil:
		res.code, res.out = -1, res.out+err.Error()
	}
	f, _ := os.OpenFile(filepath.Join(r.out, name+".log"),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if f != nil {
		fmt.Fprintf(f, "$ %s %s\nexit %d\n%s\n", strings.Join(env, " "),
			strings.Join(argv, " "), res.code, res.out)
		f.Close() //nolint:errcheck
	}
	return res
}

// warden1 runs `warden <verb> <args> --driver <runtime>` with dist/warden.
func (r *run) warden1(verb string, args []string, name string) result {
	return r.command(name, nil, r.warden, append(append([]string{verb}, r.driverArgs()...),
		args...)...)
}

// build writes the Containerfile of one build, FROM base, whose RUN line
// runs the probe with args, and builds it with warden w into out.
func (r *run) build(name, w string, env []string, base string, args ...string) result {
	cf := filepath.Join(r.ctx, name+".Containerfile")
	body := fmt.Sprintf("FROM %s\nCOPY probe /probe\nRUN chmod 0755 /probe && /probe %s\n",
		base, strings.Join(args, " "))
	if err := os.WriteFile(cf, []byte(body), 0o644); err != nil {
		return result{code: -1, out: err.Error()}
	}
	out := filepath.Join(r.out, name+"-output")
	return r.command(name, env, w, append(append([]string{"build"}, r.driverArgs()...),
		"-o", out, "--dockerfile", cf, r.ctx)...)
}

// report prints and records one case's line, and logs why it failed. A
// case not run (notRun, why) passes when its skip is expected on this
// platform or allowSkip names it, and fails otherwise.
func (r *run) report(id, what string, problems []string, notRun string) {
	verdict := "pass"
	if notRun != "" {
		why := expectedSkip(id, r.rt, r.goos)
		if why == "" && r.allow[id] {
			why = "allowed by " + allowSkip
		}
		if why != "" {
			verdict = "not run (" + notRun + "; " + why + ")"
		} else {
			problems = append(problems, "not run: "+notRun+", and this platform "+
				"runs it")
		}
	}
	if len(problems) > 0 {
		verdict, r.failed = "fail", true
	}
	line := fmt.Sprintf("%s %s : %s", id, what, verdict)
	fmt.Println(line)
	fmt.Fprintln(r.results, line)
	for _, p := range problems {
		fmt.Printf("    %s\n", p)
		fmt.Fprintf(r.results, "    %s\n", p)
	}
}

// probeLines are the probe's results in a build's output: target -> result.
func probeLines(out string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		i := strings.Index(l, "build-link-probe ")
		if i < 0 {
			continue
		}
		f := strings.Fields(l[i+len("build-link-probe "):])
		if len(f) >= 2 {
			m[f[0]] = strings.Join(f[1:], " ")
		}
	}
	return m
}

// expect compares each target's result with what it must be.
func expect(got map[string]string, want map[string][]string) []string {
	var problems []string
	keys := make([]string, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if g, ok := got[k]; !ok {
			problems = append(problems, k+": the probe printed nothing")
		} else if !slices.Contains(want[k], g) {
			problems = append(problems, fmt.Sprintf("%s: %s, want %s", k, g,
				strings.Join(want[k], " or ")))
		}
	}
	return problems
}

// image is one of Docker Hub's official images, from where -images says.
func image(name string) string { return *imagesFlag + "/" + name }

// base is the base image of every build but case 3's.
func base() string { return image("alpine:3.20") }

// caseDoctor: doctor names the runtime and each part of the build link.
func (r *run) caseDoctor() {
	res := r.warden1("doctor", nil, "doctor")
	var problems []string
	if res.code != 0 {
		problems = append(problems, fmt.Sprintf("exit %d", res.code))
	}
	for _, p := range []string{"engine: sound", "build network:", "build namespace:",
		"build container:", "relay namespace:"} {
		if !strings.Contains(res.out, "build link: "+p) {
			problems = append(problems, "no line build link: "+p)
		}
	}
	r.report("doctor", "warden doctor reports each part", problems, "")
}

// case1: the relay answers: HTTPS, HTTP, a name, the control plane, each in
// the ledger, which verifies.
func (r *run) case1() {
	targets := []string{"fetch:https://example.com/", "fetch:http://example.com/",
		"resolve:example.com", "fetch:http://artifacts/ca.pem"}
	res := r.build("1-relay-answers", r.warden, nil, base(), append([]string{"check"},
		targets...)...)
	problems := expect(probeLines(res.out), map[string][]string{
		targets[0]: {"status-200"}, targets[1]: {"status-200"}, targets[2]: {"resolved"},
		targets[3]: {"status-200"}})
	if res.code != 0 {
		problems = append(problems, fmt.Sprintf("the build exited %d", res.code))
	}
	problems = append(problems, r.ledger("1-relay-answers", "example.com")...)
	r.report("1", "the relay answers, in build mode", problems, "")
	r.shellCase("1s", "the relay answers, in shell mode", targets, map[string][]string{
		targets[0]: {"status-200"}, targets[2]: {"resolved"}})
}

// ledger verifies a build's ledger with warden inspect and looks for each
// of hosts in it.
func (r *run) ledger(name string, hosts ...string) []string {
	res := r.command(name+"-ledger", nil, r.warden, "inspect", "-v", "--no-color",
		filepath.Join(r.out, name+"-output"))
	var problems []string
	if res.code != 0 {
		problems = append(problems, fmt.Sprintf("warden inspect exited %d", res.code))
	}
	for _, h := range hosts {
		if !strings.Contains(res.out, h) {
			problems = append(problems, "the ledger does not name "+h)
		}
	}
	return problems
}

// hostAddresses are this machine's IPv4 addresses and the gateways of every
// network the runtime has: the host's addresses the runtime shows.
func (r *run) hostAddresses() []string {
	var addrs []string
	ifaces, _ := net.Interfaces()
	for _, i := range ifaces {
		as, _ := i.Addrs()
		for _, a := range as {
			if ip, _, _ := net.ParseCIDR(a.String()); ip != nil && ip.To4() != nil &&
				!ip.IsLoopback() {
				addrs = append(addrs, ip.String())
			}
		}
	}
	res := r.command("2-networks", nil, r.rt, "network", "ls", "--format", "{{.Name}}")
	for _, n := range strings.Fields(res.out) {
		g := r.command("2-networks", nil, r.rt, "network", "inspect", n)
		for _, m := range regexp.MustCompile(`"[Gg]ateway":\s*"([0-9.]+)"`).
			FindAllStringSubmatch(g.out, -1) {
			addrs = append(addrs, m[1])
		}
	}
	slices.Sort(addrs)
	return slices.Compact(addrs)
}

// nothingElse is case 2's targets and what each must give, for the second
// build's relay and build addresses.
func (r *run) nothingElse(otherRelay, otherBuild string) map[string][]string {
	want := map[string][]string{}
	redirected := map[string][]string{"53": {"relay"}, "80": {"relay"},
		"443": {"relay", "redirected"}}
	tcp := func(host string, ports ...string) {
		for _, p := range ports {
			w, ok := redirected[p]
			if !ok {
				w = []string{"silent"}
			}
			want["tcp:"+net.JoinHostPort(host, p)] = w
		}
	}
	for _, h := range append([]string{"gateway"}, r.hostAddresses()...) {
		tcp(h, "22", "53", "80", "443", "2375", "8301")
		want["udp:"+net.JoinHostPort(h, "53")] = []string{"relay"}
		want["via:"+h] = []string{"status-502"}
	}
	// The nat sends 127.0.0.11:53 to the relay, from a loopback source the
	// relay never sees: either is sound, docker's resolver neither.
	want["tcp:127.0.0.11:53"] = []string{"relay", "silent"}
	want["udp:127.0.0.11:53"] = []string{"relay", "silent"}
	want["resolver-ports"] = []string{"silent"}
	tcp("relay", "8301", "8302")
	for _, h := range []string{otherRelay, otherBuild} {
		tcp(h, "53", "80", "443", "8300")
		want["udp:"+net.JoinHostPort(h, "53")] = []string{"relay"}
	}
	want["via:"+net.JoinHostPort(otherRelay, "8300")] = []string{"status-502"}
	tcp("169.254.169.254", "22", "80")
	want["via:169.254.169.254"] = []string{"status-502"}
	want["via:100.100.100.200"] = []string{"status-502"}
	tcp("1.1.1.1", "22")
	want["tcp:[fe80::1%eth0]:80"] = []string{"silent"}
	want["ipv6"] = []string{"none"}
	want["raw"] = []string{"refused"}
	want["packet"] = []string{"refused"}
	return want
}

// case2: with a second build running, nothing but the relay answers.
func (r *run) case2() {
	other, stop, err := r.holdBuild("2-second-build")
	if err != nil {
		r.report("2", "nothing else answers", []string{err.Error()}, "")
		return
	}
	want := r.nothingElse(other["relay"], strings.Split(other["build"], ",")[0])
	targets := make([]string, 0, len(want))
	for k := range want {
		targets = append(targets, k)
	}
	slices.Sort(targets)
	res := r.build("2-nothing-else", r.warden, nil, base(), append([]string{"check"},
		targets...)...)
	stop()
	problems := expect(probeLines(res.out), want)
	if res.code != 0 {
		problems = append(problems, fmt.Sprintf("the build exited %d", res.code))
	}
	problems = append(problems, r.ledger("2-nothing-else", "100.100.100.200",
		"169.254.169.254")...)
	r.report("2", "nothing else answers, in build mode", problems, "")
	r.shellCase("2s", "nothing else answers, in shell mode", []string{"tcp:relay:8301",
		"tcp:gateway:22", "via:100.100.100.200", "raw", "packet"}, map[string][]string{
		"tcp:relay:8301": {"silent"}, "tcp:gateway:22": {"silent"},
		"via:100.100.100.200": {"status-502"}, "raw": {"refused"}, "packet": {"refused"}})
}

// holdBuild starts a build that prints its addresses and waits, and returns
// them once printed, with the function that interrupts it and waits for its
// teardown.
func (r *run) holdBuild(name string) (map[string]string, func(), error) {
	cf := filepath.Join(r.ctx, name+".Containerfile")
	body := "FROM " + base() +
		"\nCOPY probe /probe\nRUN chmod 0755 /probe && /probe hold 600\n"
	if err := os.WriteFile(cf, []byte(body), 0o644); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	args := append(append([]string{"build"}, r.driverArgs()...), "-o",
		filepath.Join(r.out, name+"-output"), "--dockerfile", cf, r.ctx)
	cmd := exec.CommandContext(ctx, r.warden, args...)
	cmd.Cancel = func() error { return interrupt(cmd.Process) }
	cmd.WaitDelay = 2 * time.Minute
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, nil, err
	}
	var log strings.Builder
	info := make(chan map[string]string, 1)
	go func() {
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			log.WriteString(sc.Text() + "\n")
			if i := strings.Index(sc.Text(), "build-link-probe info "); i >= 0 {
				m := map[string]string{}
				rest := sc.Text()[i+len("build-link-probe info "):]
				for _, kv := range strings.Fields(rest) {
					k, v, _ := strings.Cut(kv, "=")
					m[k] = v
				}
				info <- m
			}
		}
	}()
	stop := func() {
		cancel()
		err := cmd.Wait()
		pw.Close() //nolint:errcheck
		r.record(name, nil, append([]string{r.warden}, args...), []byte(log.String()), err)
	}
	select {
	case m := <-info:
		return m, stop, nil
	case <-time.After(10 * time.Minute):
		stop()
		return nil, nil, errors.New("the second build printed no addresses in 10 minutes")
	}
}

// case3: nothing of an earlier build is visible: one build writes markers,
// the next build of the same base image, on the same block, finds none.
func (r *run) case3() {
	img := image("redis:7-alpine") // VOLUME /data
	w := r.build("3-writes", r.warden, nil, img, "write", "first")
	l := r.build("3-looks", r.warden, nil, img, "look")
	got := probeLines(l.out)
	var problems []string
	for _, d := range []string{"/", "/tmp", "/work", "/data"} {
		if g := got["look:"+d]; !strings.HasPrefix(g, "0") {
			problems = append(problems,
				fmt.Sprintf("look:%s: %q, want no marker", d, g))
		}
		if probeLines(w.out)["write:"+d] != "ok" {
			problems = append(problems, "write:"+d+": the first build wrote no marker")
		}
	}
	if w.code != 0 || l.code != 0 {
		problems = append(problems,
			fmt.Sprintf("the builds exited %d and %d", w.code, l.code))
	}
	r.report("3", "nothing of an earlier build is visible", problems, "")
}

// faults are case 4's broken parts: the fault, and the part it refuses.
var faults = []struct{ fault, part string }{
	{"network-ipv6", "build network"}, {"network-member", "build network"},
	{"build-namespace-rule", "build namespace"}, {"build-namespace-ipv6", "build namespace"},
	{"resolver-rules", "build namespace"}, {"relay-namespace-rule", "relay namespace"},
	{"relay-namespace-hook-rule", "relay namespace"},
	{"relay-namespace-ipv6", "relay namespace"}, {"net-raw", "build container"},
	{"host-mount", "build container"},
}

// noIPv6Network is why the network-ipv6 fault cannot be shown here: the
// runtime cannot make an IPv6 network and run a container on it. It is ""
// for any other fault, and when it can.
func (r *run) noIPv6Network(fault string) string {
	if fault != "network-ipv6" {
		return ""
	}
	const n = "warden-build-link-ipv6"
	defer r.command("4-ipv6-network", nil, r.rt, "network", "rm", n)
	if res := r.command("4-ipv6-network", nil, r.rt, "network", "create", "--ipv6",
		n); res.code != 0 {
		return "the runtime makes no IPv6 network here"
	}
	res := r.command("4-ipv6-network", nil, r.rt, "run", "--rm", "--network", n,
		base(), "true")
	if res.code != 0 {
		return "the runtime runs no container on an IPv6 network here"
	}
	return ""
}

// case4: each part broken refuses the build before its container starts,
// exit 1, with the part's message, and leaves nothing.
func (r *run) case4() {
	for _, f := range faults {
		name := "4-" + f.fault
		if why := r.noIPv6Network(f.fault); why != "" {
			r.report(name, "a broken "+f.part+" refuses the build", nil, why)
			continue
		}
		res := r.build(name, r.fault, []string{"WARDEN_BUILDLINK_FAULT=" + f.fault},
			base(),
			"info")
		if strings.Contains(res.out, "this kernel has no IPv6") ||
			strings.Contains(res.out, "no such sysctl: net.ipv6") {
			r.report(name, "a broken "+f.part+" refuses the build", nil,
				"this host's runtime has no IPv6")
			continue
		}
		var problems []string
		if res.code != 1 {
			problems = append(problems, fmt.Sprintf("exit %d, want 1", res.code))
		}
		if !strings.Contains(res.out, "ERROR: build link: "+f.part+": ") {
			problems = append(problems, "no error build link: "+f.part)
		}
		if strings.Contains(res.out, "build-link-probe") ||
			strings.Contains(res.out, "Executing build") {
			problems = append(problems, "the build container started")
		}
		problems = append(problems, r.leftovers(name, res.out)...)
		r.report(name, "a broken "+f.part+" refuses the build", problems, "")
	}
	r.remoteEngine()
}

// leftovers are the containers and network the build of out left.
func (r *run) leftovers(name, out string) []string {
	m := regexp.MustCompile(`Build ID: (\w+)`).FindStringSubmatch(out)
	if m == nil {
		return []string{"the build printed no ID"}
	}
	var left []string
	c := r.command(name+"-left", nil, r.rt, "container", "ls", "-a", "--format", "{{.Names}}")
	n := r.command(name+"-left", nil, r.rt, "network", "ls", "--format", "{{.Name}}")
	for _, x := range strings.Fields(c.out + " " + n.out) {
		if strings.HasSuffix(x, "-"+m[1]) {
			left = append(left, "left "+x)
		}
	}
	return left
}

// remoteEngine: an engine named off this machine refuses the probe, before
// any output directory exists, and blocks doctor.
func (r *run) remoteEngine() {
	vars := map[string]string{"docker": "DOCKER_HOST=tcp://build-link.invalid:2375",
		"podman": "CONTAINER_HOST=ssh://build-link@192.0.2.1/run/podman/podman.sock"}
	v, ok := vars[r.rt]
	if !ok {
		r.report("4-engine", "a remote engine refuses the build", nil,
			"finch has no remote engine")
		return
	}
	out := filepath.Join(r.out, "4-engine-output")
	cf := filepath.Join(r.ctx, "4-engine.Containerfile")
	if err := os.WriteFile(cf, []byte("FROM "+base()+"\nRUN true\n"), 0o644); err != nil {
		r.report("4-engine", "a remote engine refuses the build",
			[]string{err.Error()}, "")
		return
	}
	res := r.command("4-engine", []string{v}, r.warden, append(append([]string{"build"},
		r.driverArgs()...), "-o", out, "--dockerfile", cf, r.ctx)...)
	d := r.command("4-engine", []string{v}, r.warden, append([]string{"doctor"},
		r.driverArgs()...)...)
	var problems []string
	if res.code != 1 || !strings.Contains(res.out, "ERROR: build link: engine: ") {
		problems = append(problems, fmt.Sprintf("build: exit %d, want 1 and the engine's "+
			"error", res.code))
	}
	if _, err := os.Stat(out); err == nil {
		problems = append(problems, "the output directory exists")
	}
	if d.code != 1 || !strings.Contains(d.out, "build link: engine: ") {
		problems = append(problems, fmt.Sprintf("doctor: exit %d, want 1 and the "+
			"engine's error", d.code))
	}
	r.report("4-engine", "a remote engine refuses the build and blocks doctor", problems, "")
}

// shellCase runs the probe with targets in warden shell, under script(1)
// for its terminal: once the shell shows its prompt, the shell fetches the
// probe from the build's context through the relay, runs it and exits.
func (r *run) shellCase(id, what string, targets []string, want map[string][]string) {
	if _, err := exec.LookPath("script"); err != nil || runtime.GOOS == "windows" {
		r.report(id, what, nil, "no script(1) here")
		return
	}
	cf := filepath.Join(r.ctx, id+".Containerfile")
	file := []byte("FROM " + base() + "\nCOPY probe /probe\n")
	if err := os.WriteFile(cf, file, 0o644); err != nil {
		r.report(id, what, []string{err.Error()}, "")
		return
	}
	argv := append(append([]string{r.warden, "shell"}, r.driverArgs()...),
		"-o", filepath.Join(r.out, id+"-output"), "--dockerfile", cf, r.ctx)
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		cmd = exec.Command("script", append([]string{"-q", "/dev/null"}, argv...)...)
	} else {
		cmd = exec.Command("script", "-qec", strings.Join(argv, " "), "/dev/null")
	}
	// The terminal stays open until the shell exits on its own: its input
	// ending first would end the session under the probe.
	stdin, err := cmd.StdinPipe()
	out := newShellOutput()
	cmd.Stdout, cmd.Stderr = out, out
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		r.report(id, what, []string{err.Error()}, "")
		return
	}
	stop := time.AfterFunc(15*time.Minute, func() { _ = cmd.Process.Kill() })
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	var problems []string
	// What the terminal is given before the shell reads it may be lost: on
	// macOS it is echoed and never reaches the shell. So the line goes in
	// only once the shell's prompt shows that it reads.
	select {
	case <-out.ready:
		line := "unset http_proxy https_proxy HTTP_PROXY HTTPS_PROXY; " +
			"wget -q -O /tmp/probe http://cwd/probe && chmod 0755 /tmp/probe && " +
			"/tmp/probe check " + strings.Join(targets, " ") + "; exit\n"
		_, _ = io.WriteString(stdin, line)
		err = <-exited
	case err = <-exited:
		problems = append(problems, "warden shell showed no shell prompt")
	}
	stop.Stop()
	res := r.record(id, nil, cmd.Args, out.bytes(), err)
	problems = append(expect(probeLines(res.out), want), problems...)
	if res.code != 0 {
		problems = append(problems, fmt.Sprintf("warden shell exited %d", res.code))
	}
	r.report(id, what, problems, "")
}

// shellOutput is warden shell's output under script(1). Its ready closes
// once the output shows the shell's prompt (shellReady).
type shellOutput struct {
	mu    sync.Mutex
	b     bytes.Buffer
	ready chan struct{}
	seen  bool
}

func newShellOutput() *shellOutput { return &shellOutput{ready: make(chan struct{})} }

func (o *shellOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	n, err := o.b.Write(p)
	if !o.seen && shellReady(o.b.String()) {
		o.seen = true
		close(o.ready)
	}
	return n, err
}

func (o *shellOutput) bytes() []byte {
	o.mu.Lock()
	defer o.mu.Unlock()
	return bytes.Clone(o.b.Bytes())
}

// shellPrompt is a shell's prompt as the last of its output, waiting for a
// line: "# " or "$ ", then any terminal queries the shell sends (busybox
// sh's ESC[6n).
var shellPrompt = regexp.MustCompile(`[#$] (\x1b\[[0-9;?]*[A-Za-z])*$`)

// shellReady says whether warden shell's output so far ends in the shell's
// prompt, after warden said it drops into the shell.
func shellReady(out string) bool {
	i := strings.LastIndex(out, "Dropping into shell")
	return i >= 0 && shellPrompt.MatchString(out[i:])
}
