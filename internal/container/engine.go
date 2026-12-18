package container

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path"
	"runtime"
	"strconv"
	"strings"
	"unicode"

	"github.com/buildwarden/buildwarden/driver"
)

// engine is where the runtime reaches its engine, as the runtime itself
// resolves it: the build link's host parts are that engine's host's, so a
// build runs only on an engine on this machine (the build link's engine
// part, docs/guide.md, "The build link").
type engine struct {
	// endpoint is the engine's address as the runtime names it
	// (unix:///var/run/docker.sock, ssh://core@127.0.0.1:53685/...), or
	// words for a runtime that names none.
	endpoint string
	// from is where the endpoint came from, for messages.
	from string
	// fix selects an engine on this machine instead, for that source.
	fix string
	// local is whether the engine is on this machine.
	local bool
}

// resolveEngine returns the engine the runtime rt reaches: docker from
// DOCKER_HOST, else its current context (DOCKER_CONTEXT or the one selected);
// podman from CONTAINER_HOST, else CONTAINER_CONNECTION's connection, else
// its default connection whenever podman is a client of a service (always
// on macOS and Windows; on Linux, as podman reports it, and with no default
// connection there, the service's default socket); finch always runs its
// own. It runs the runtime's local configuration commands, and on Linux
// podman's report of its mode, which asks the service only when podman is
// already its client.
func resolveEngine(rt string) (engine, error) {
	switch rt {
	case "docker":
		return dockerEngine()
	case "podman":
		return podmanEngine()
	}
	return engine{endpoint: "finch on this machine", from: "finch", local: true}, nil
}

func dockerEngine() (engine, error) {
	if h := os.Getenv("DOCKER_HOST"); h != "" {
		return classify(engine{endpoint: h, from: "DOCKER_HOST",
			fix: "unset DOCKER_HOST"}), nil
	}
	out, err := runtimeConfig("docker", "context", "inspect", "--format",
		"{{.Name}} {{.Endpoints.docker.Host}}")
	name, host, ok := strings.Cut(out, " ")
	if err != nil || !ok || host == "" {
		return engine{}, unreadEngine("docker", "docker context inspect", err, out)
	}
	e := engine{endpoint: host, from: "docker's current context " + printable(name),
		fix: "docker context use default, or another context on this machine " +
			"(docker context ls)"}
	if os.Getenv("DOCKER_CONTEXT") != "" {
		e.from = "DOCKER_CONTEXT names the context " + printable(name)
		e.fix = "unset DOCKER_CONTEXT, or set it to a context on this machine " +
			"(docker context ls)"
	}
	return classify(e), nil
}

func podmanEngine() (engine, error) {
	if h := os.Getenv("CONTAINER_HOST"); h != "" {
		return classify(engine{endpoint: h, from: "CONTAINER_HOST",
			fix: "unset CONTAINER_HOST"}), nil
	}
	want := os.Getenv("CONTAINER_CONNECTION")
	if want == "" && !podmanAlwaysRemote {
		remote, err := podmanIsRemote()
		if err != nil {
			return engine{}, err
		}
		if !remote {
			return engine{endpoint: "podman on this machine", from: "podman",
				local: true}, nil
		}
	}
	e, found, err := podmanConnection(want)
	if err != nil || found {
		return e, err
	}
	if want != "" {
		return engine{}, linkError(partEngine, "set CONTAINER_CONNECTION to a "+
			"connection podman system connection list shows, or unset it",
			"CONTAINER_CONNECTION names the connection %s, which podman does not have",
			printable(want))
	}
	if !podmanAlwaysRemote {
		// A client on Linux with no connection reaches the service's
		// default socket, on this machine.
		return engine{endpoint: podmanDefaultSocket(),
			from:  "podman's default socket, no connection being set",
			local: true}, nil
	}
	return engine{}, linkError(partEngine, "podman machine init, or podman system "+
		"connection default <a connection on this machine>",
		"podman has no default connection (podman system connection list)")
}

// podmanConnection returns the connection podman lists under the name want,
// or its default one when want is empty, classified, and whether it has it.
func podmanConnection(want string) (engine, bool, error) {
	out, err := runtimeConfig("podman", "system", "connection", "list", "--format",
		"{{.Name}}\t{{.URI}}\t{{.Default}}")
	if err != nil {
		return engine{}, false, unreadEngine("podman", "podman system connection list",
			err, out)
	}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 3 {
			continue
		}
		if (want != "" && f[0] == want) || (want == "" && f[2] == "true") {
			name := printable(f[0])
			e := engine{endpoint: f[1],
				from: "podman's default connection " + name,
				fix: "podman system connection default <a connection on this " +
					"machine> (podman system connection list)"}
			if want != "" {
				e.from = "CONTAINER_CONNECTION names the connection " + name
				e.fix = connectionFix
			}
			return classify(e), true, nil
		}
	}
	return engine{}, false, nil
}

// connectionFix is the fix for a CONTAINER_CONNECTION that names a remote
// connection.
const connectionFix = "unset CONTAINER_CONNECTION, or set it to a connection on this " +
	"machine (podman system connection list)"

// podmanAlwaysRemote is whether podman is always a client of a service, by
// its default connection when no variable names one: on macOS and Windows,
// of its machine. On Linux podman runs its containers itself unless it is
// told otherwise (podmanIsRemote). Tests set it.
var podmanAlwaysRemote = runtime.GOOS != "linux"

// podmanDefaultSocket is the socket podman on Linux reaches as a client of
// a service when no connection is set, as podman itself resolves it: the
// rootful service's, or the rootless one's under the user's runtime
// directory.
func podmanDefaultSocket() string {
	uid := os.Geteuid()
	if uid == 0 {
		return "unix:///run/podman/podman.sock"
	}
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = "/run/user/" + strconv.Itoa(uid)
	}
	return "unix://" + path.Join(dir, "podman", "podman.sock")
}

// podmanInfoRemote is podman's own report of whether it is a client of a
// service: podman-remote, or containers.conf's [engine] remote = true, with
// no variable set.
var podmanInfoRemote = []string{"info", "--format", "{{.Host.ServiceIsRemote}}"}

// podmanIsRemote asks podman whether it is a client of a service, in which
// case it reaches its default connection. Run by podman itself, the query
// asks no service; run as a client, it asks the service, so one that does
// not answer leaves the engine unknown, and the build is refused.
func podmanIsRemote() (bool, error) {
	out, err := runtimeConfig("podman", podmanInfoRemote...)
	if err == nil && (out == "true" || out == "false") {
		return out == "true", nil
	}
	return false, unreadEngine("podman", "podman "+strings.Join(podmanInfoRemote, " "),
		err, out)
}

// runtimeConfig runs a runtime's command that reads its own configuration,
// within doctorTimeout, and returns its trimmed standard output.
func runtimeConfig(rt string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), doctorTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, rt, args...).Output()
	return strings.TrimSpace(string(out)), withStderr(err)
}

// unreadEngine is the error for a runtime whose engine endpoint could not be
// read: the build is refused, since its engine could be anywhere.
func unreadEngine(rt, command string, err error, out string) error {
	what := "printed " + strconv.Quote(out)
	if err != nil {
		what = "failed: " + err.Error()
	}
	return linkError(partEngine, "check the runtime: "+command,
		"could not tell where the %s engine is (`%s` %s)", rt, command, what)
}

// classify sets e.local from its endpoint. A unix socket, a named pipe or a
// socket the init system passes (fd://) is on this machine; ssh and tcp are
// when their host is a loopback address, as podman machine's connection and
// a VM's forwarded socket are. Anything else is not.
func classify(e engine) engine {
	u, err := url.Parse(e.endpoint)
	if err != nil {
		return e
	}
	switch u.Scheme {
	case "unix", "npipe", "fd":
		e.local = true
	case "ssh", "tcp", "http", "https":
		host := u.Hostname()
		ip := net.ParseIP(host)
		e.local = host == "localhost" || (ip != nil && ip.IsLoopback())
	}
	return e
}

// checkEngineLink refuses a runtime whose engine is not on this machine, and
// returns the engine otherwise. run's probe, run and doctor call it.
func checkEngineLink(rt string) (engine, error) {
	e, err := resolveEngine(rt)
	if err != nil {
		return engine{}, err
	}
	if !e.local {
		return engine{}, linkError(partEngine, "use an engine on this machine: "+e.fix,
			"the %s engine is at %s (%s), not on this machine", rt,
			printable(e.endpoint), e.from)
	}
	return e, nil
}

// printable is s as it is when every character of it prints, else quoted: a
// value from a variable or a runtime's configuration may hold anything.
func printable(s string) string {
	if strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return strconv.Quote(s)
	}
	return s
}

// linkError is a fixable error of the build link's part: "build link:
// <part>: <what is wrong>", with its fix.
func linkError(part, fix, format string, args ...any) error {
	return driver.Fixable(fix, "%s", "build link: "+part+": "+fmt.Sprintf(format, args...))
}
