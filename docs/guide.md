# The container driver

The container driver, `warden-driver-container`, is the driver `warden` runs
by default. This guide is its part of BuildWarden's
[documentation](https://buildwarden.github.io/buildwarden/), which has the
rest: installing `warden`, the configuration file, the CLI and the other
drivers. [How it works](how-it-works.md) has the driver's flow as pseudocode.

`--driver container` (default)

The container driver runs builds in an unprivileged OCI container on a
network of its own. The relay runs as a sidecar container, and a privileged
init container applies the rules of the build's and the relay's network
namespaces. Each build checks its [build link](#the-build-link) before it
starts.

## Requirements

- Finch, Podman, or Docker
- Works on: macOS, Linux, Windows — any platform with a container runtime
- Access to GitHub for the [relay](#the-relay)'s release, or a mirror of it
- `warden` later than 0.7.0-dev.9: that one and any older one refuse the
  driver, whose `describe` leaves out a capability they require. `make warden` builds one that matches ([Building from
  source](#building-from-source))

No additional setup is needed beyond installing a container runtime. The
driver is one file: `warden-io`, which it puts into every build container, is
embedded in it. A release's driver can be copied anywhere by itself; one
built from source still needs its source tree for a helper image ([Building
from source](#building-from-source)).

Heavy builds (PyTorch, for example) need a larger runtime VM on macOS. For Finch,
in `~/.finch/finch.yaml`:

```yaml
cpus: 6
memory: 16GiB
datadisk: 150GiB
```

## Choosing the runtime

With no runtime named, `warden` uses the first of `finch`, `podman` and
`docker` that answers within 3 seconds. When both `docker` and `podman` are
installed and running, `podman` is chosen; earlier releases chose `docker`.
To use another runtime, such as `docker`, name it with `--runtime`,
`WARDEN_CTR_CLI` or `[driver.container] cli` (old name `[runtime] cli`,
read until 1.0):

```sh
warden build --driver container --runtime podman --dockerfile Dockerfile
```

```toml
[driver.container]
cli = "podman"
```

The value is one of those three names and nothing else: not a path, and not
another program. `warden` runs the runtime by that name, looked up on
`PATH`, with its own arguments, so whatever a runtime needs beyond its name
is set up outside `warden`:

- A runtime installed outside `PATH`: add its directory to `PATH`.
- A context or connection other than the default: set the runtime's own
  variables (`DOCKER_CONTEXT`, `DOCKER_HOST`, `CONTAINER_CONNECTION`,
  `CONTAINER_HOST`) in the environment `warden` runs in. The runtime
  inherits them. They must select an engine on this machine: a remote one
  is refused ([The build link](#the-build-link)).

Any other value in effect stops `build`, `shell`, `doctor` and `clean`
before anything is run, with an error that says where the value is set and
what to change. A project's `warden.toml` can choose among the three, and
`--runtime` or `WARDEN_CTR_CLI` replaces its choice with yours.

A runtime you name is used, or the command stops: one that is not on
`PATH` stops `build` and `shell` before any output directory exists. One
whose VM or daemon is stopped fails `build` and `shell` at their first call
to the runtime, its version query, with an error that says to start it and
to check with `warden doctor`; the output directory is left, as after any
failed build. `doctor` asks the runtime for its engine's version, waiting
up to 10 seconds, and is blocked by either. `warden` does not fall back to
detection, so start the runtime or name another.

With no runtime named, `doctor` detects it as a build does and reports the
runtime a build would use. When none answers within 3 seconds, it asks each
installed runtime again with up to 10 seconds; one that answers then is
running but too slow for detection, and `doctor` is blocked with the fix to
name it.

finch on macOS and Windows runs in a VM, and is checked with `finch vm
status`, which never starts it (`finch version` would). A build whose
runtime is finch starts its stopped VM itself, at its first call to finch,
printing a line that says so and finch's own output, unless
`[driver.container] start_finch_vm = false`; then the build fails there
with the fix to start it, naming the setting:

```toml
[driver.container]
start_finch_vm = false   # never start finch's VM; the default is true
```

With no runtime named, a runtime that is already up is chosen over starting
finch: a stopped finch is the runtime only when podman and docker are not
up. `doctor` reports a stopped VM without starting it: with the setting
true it names finch, prints the line that says a build starts it, and is
not blocked; with the setting false it is blocked. finch on Linux has no
VM, keeps its version query, and ignores the key. [finch's
VM](#finchs-vm) has the messages.

The setting belongs to the container driver. A build with a VM driver does
not read it, so one `warden.toml` can hold `cli` beside the VM drivers'
settings. `warden clean` is the exception: under `qemu` and `vz` it also
removes leftover containers, and checks the setting there.
[The container runtime](#the-container-runtime) has the
precedence, the commands that check the value and the error.

## How It Works

- Builds what you name: a Dockerfile/Containerfile, or a script in an image
  ([Examples](#examples)). It looks for neither, and has no default image
- The relay container answers all of the build's network traffic (MITM
  proxy and DNS), and reaches only what a host-mode relay reaches
- The build container has no `CAP_NET_ADMIN` and no `CAP_NET_RAW`, and runs
  with no-new-privileges: it cannot change its network rules or go around
  them
- The rules of both namespaces are applied by a one-shot init container, and
  each build checks them, with the rest of its build link, before it starts
  ([The build link](#the-build-link))

## The relay

The relay is a program of its own,
[buildwarden/buildwarden-relay](https://github.com/buildwarden/buildwarden-relay),
and the driver runs a release of it. With nothing set, that is the one this
version of the driver pins,
`https://github.com/buildwarden/buildwarden-relay/releases/download/v1.0.0-dev.1/`.
The first build downloads its Linux binary for this machine's architecture
and makes a small image of it, which holds the binary and nothing else:

```text
[warden] Downloading relay 1.0.0-dev.1 from https://github.com/buildwarden/buildwarden-relay/releases/download/v1.0.0-dev.1/
[warden] Building relay image: warden-relay-image:b667ff127ed41887db27f63dfa1e117fc6c189c9b165dd93f25cec0d7aaefc97
```

Later builds use both again and print neither line; each still reads the
release's manifest, so it needs the source. The binary is kept in warden's
cache directory, which `warden clean --cache` empties. The image is named by
its content and kept by the runtime, like the driver's other images: `warden
clean` leaves it, and the runtime's own `image rm` removes it.

This release takes `[relay] trailing_download_timeout_seconds`, how long the
relay waits, when a build completes, for downloads still running
([Configuration](https://buildwarden.github.io/buildwarden/guide/configuration.html#downloads-still-running-when-a-build-completes-relay-trailing_download_timeout_seconds)).
With an older one in `relay_source`, a build that sets it stops at the claim.

### Another release, a mirror, or your own relay

The three common keys, in `[driver.container]` or in `[driver]`, say where
the release comes from, what is taken of it and what is checked:

```toml
[driver.container]
relay_source = "https://mirror.example/relay/v0.4.0/"
relay_verify = "manifest"
```

| Key | What it is | Unset |
|---|---|---|
| `relay_source` | an `https` URL or a path: a release's base or directory, its `relay-release.json`, or one relay binary | the release above |
| `relay_shapes` | what to take of the release, in order. This driver runs one entry, `binary:linux/native`, the Linux binary for this machine's architecture | `["binary:linux/native"]` |
| `relay_verify` | `none`, `manifest`, or `sha256:<hex>` of the manifest or the one binary | `none`: nothing is checked |

A source is used exclusively: one that cannot be read, that has no binary for
this architecture or that fails its check stops the build, and no other is
tried. The binary is copied into the build's own directory before it is
checked, and that copy is what runs. [The relay's
release](https://buildwarden.github.io/buildwarden/guide/configuration.html#the-relays-release)
has the rest: URLs, proxies, and what each check covers.

A relay you built yourself is a source like any other. It is the Linux
binary, on macOS and Windows too:

```toml
[driver.container]
relay_source = "/home/ana/relay_linux_amd64"
```

### Naming an image

`[driver.container] relay_image` (old name `[runtime] relay_image`), or
`WARDEN_RELAY_IMAGE`, which replaces it, names an image to run in place of a
release. (`WARDEN_IMAGE`, which was that variable, now names the image a build's
script runs in.)

```toml
[driver.container]
relay_image = "registry.example/relay:v1"
```

The image's entry point is the relay, and takes the relay's launch arguments
(`--mode=container --claim-addr=<address>:<port> --build-if=<name>`). This
Containerfile, beside a relay's Linux binary called `relay`, makes one:

```dockerfile
FROM scratch
COPY --chmod=0555 relay /relay
USER 65532:65532
ENTRYPOINT ["/relay"]
```

An image that the runtime already has is used as it is, and one it has not is
pulled:

```text
[warden] Using relay image: registry.example/relay:v1
[warden] Pulling relay image: registry.example/relay:v1
```

So a tag that was moved to another image is not noticed while the runtime
has the old one: name a version or a digest. An image that cannot be pulled
stops the build, and nothing else is tried. An image of BuildWarden's earlier
relay, `ghcr.io/buildwarden/relay` among them, does not take these arguments
and is not supported.

### How the relay runs

The relay's container is started the same way for either image: with a
read-only root, no capability, no-new-privileges, and
`net.ipv4.ip_unprivileged_port_start` at 0 in its own network namespace, so
that an ordinary user can listen on 53, 80 and 443. The driver's own image
runs it as user 65532; a named image's user is its own. The relay asks the
IPv4 name servers of its own container's `/etc/resolv.conf`, which the
runtime writes, and no other.

### The relay's errors

`build`, `shell` and `doctor` refuse a setting that cannot be used, before
anything is created or downloaded:

| Error | The fix |
|---|---|
| `<where> is "dev": the driver no longer builds a relay from source` | `remove it to use the released relay, or set relay_source to a relay binary you built` |
| `<where> is "<value>": not an image reference` | `set it to an image reference such as registry.example/relay:v1, or remove it` |
| `<where relay_image is set> and <where the other key is set> are both set: a named relay image is not taken from a release`, for `relay_source`, `relay_shapes` or `relay_verify` | `remove one of them; to keep <key> for other drivers, set it under their own [driver.<name>] tables` |

An image reference that starts with `-`, or that holds a space or a character
that does not print, is refused, as it would reach the runtime's command line
as an option.

A relay that does not start stops the build:

| Error | The fix |
|---|---|
| `the relay image: error pulling image <image>: <status>` | `check that <where> names an image the container runtime has or can pull` |
| `the relay (<image or source>) cannot be run: <the runtime's error>` | `check that <where> names a relay for this machine, or an image whose entry point is one` |
| `the relay (<image or source>) stopped as it started, exit code <n>:` and the last lines of its log | `check that <where> names a relay that takes the launch arguments` |
| `the relay's container has no IPv4 resolver in /etc/resolv.conf` | `give the container runtime an IPv4 DNS server` |

## Concurrent builds on one runtime

Each build gets its own network on the runtime, a /29 block of
`100.64.87.0/24` (32 blocks in all). Builds of one HOME take blocks in turn.
Builds that share a runtime from different HOMEs or users (another HOME or
user on the same finch VM, Docker daemon or rootful podman) can create a
network on the same block at the same moment. Each build checks the runtime's
networks after creating its own. If it finds another build on its block, it
gives that block up and tries the next:

```text
[warden] network 100.64.87.0/29 was also created by warden-abc12345 at the same time; trying the next /29
```

If that check cannot read the runtime's networks at first, the build reads
them again, up to 5 times in all:

```text
[warden] reading the runtime's networks failed (<error>); reading them again (2 of 5)
```

Neither line needs any action: the build goes on. If all 32 blocks are taken,
the build fails with `no available /29 subnet in 100.64.87.0/24` and the fix:
run `warden clean` to remove leftover networks of builds that are no longer
running.

## The build link

The build link is the only network path of a build: from the build to its
relay, and from the relay out (BuildWarden's driver contract, DRV-79 to
DRV-83). Every configuration of this driver keeps it **by configuration**
(DRV-80), and no setting changes that. A configuration is a runtime on a
host system: finch on macOS, Windows (its VM) and Linux; Docker Desktop on
macOS and Windows, and docker on Linux, rootful or rootless; podman machine
on macOS and Windows, and podman on Linux, rootful or rootless. In each, the
build's network is a bridge the runtime makes on its host, and the link
holds because of the rules the driver puts in the build's and the relay's
namespaces and the settings it creates them with.

Its parts, and what each build checks of them before its build container
starts:

| Part | Sound when |
|---|---|
| `engine` | the runtime's engine is on this machine: a unix socket or a named pipe, or ssh or tcp to a loopback address (podman machine, a VM here). It is the endpoint the runtime resolves: docker's `DOCKER_HOST`, else `DOCKER_CONTEXT` or its current context; podman's `CONTAINER_HOST`, else `CONTAINER_CONNECTION` or its default connection (on Linux, with neither set, podman itself, unless `podman info` reports it a client of a service: podman-remote, or `remote = true` under `[engine]` in `containers.conf`, whose engine with no default connection is the service's default socket on this machine); finch is always local |
| `build network` | `warden-<id>` has the build's /29, no IPv6, and no member but the build's namespace holder and relay |
| `build namespace` | the holder's namespace has exactly the driver's rules, in both netfilter backends (legacy and nftables), and IPv6 off: the rules the runtime put there are removed; DNS, HTTP and HTTPS to any address go to the relay; the build reaches only the relay's ports 53, 80, 443 and 8300 and its own loopback (not docker's resolver on 127.0.0.11); nothing reaches the build unasked |
| `build container` | the runtime created it as asked, whatever its defaults add: without `NET_RAW` or `NET_ADMIN`, not privileged, with no-new-privileges, sharing no namespace with the host, with no mount but its image's own volumes, and no device |
| `relay namespace` | the relay's namespace has exactly the driver's rules and IPv6 off, besides the runtime's resolver (docker's redirection of `127.0.0.11`, which the relay resolves names through): a rule the runtime, a hook or a plugin put there before the driver's rules is refused, as is one added after them; the relay reaches name servers of its own `resolv.conf` on port 53, and never loopback elsewhere, private or link-local addresses, the cloud metadata addresses, or `100.64.87.0/24` (every build's network) |

The check uses the build's own privilege, the runtime's engine, through
which the driver already runs its privileged init container, so it sees
every part: it reads both namespaces with that image and the network and
the container through the runtime's inspect. `warden doctor` needs no more
than that either.

The first unsound part stops the build or shell before the build container
starts, with exit 1, and everything the build made is removed:

```text
[warden] ERROR: build link: <part>: <what is wrong>
  To fix: <the fix>
```

| Part | What is wrong | The fix |
|---|---|---|
| `engine` | `the <runtime> engine is at <endpoint> (<where it came from>), not on this machine` | `use an engine on this machine: <unset the variable, or select a local context or connection>` |
| `build network` | `network warden-<id> has <IPv6 enabled \| subnet <s> \| member <name>>` | for IPv6 and the subnet, `the runtime changed what warden asked for; check its network defaults`; for a member, `remove <name> from the network; warden clean removes a build's leftovers` |
| `build namespace`, `relay namespace` | `<the namespace> <has IPv6 enabled \| has a rule warden did not add: <rule> \| lacks a rule warden added: <rule>>` | `stop what adds rules to containers' namespaces; warden doctor checks the runtime` |
| `build container` | `the runtime created warden-build-<id> with <capability NET_RAW \| mount <src> on <dst> \| device <d> \| <ns> namespace shared \| privileged \| no-new-privileges off>` | `remove the runtime default that adds it (podman: containers.conf, [containers])` |

The `engine` error comes before anything is created, with no output
directory. `warden doctor` reports each part after the runtime's line, and
is blocked by a remote engine:

```text
build link: engine: sound (unix:///var/run/docker.sock)
build link: build network: made by each build and checked before it starts
build link: build namespace: made by each build and checked before it starts
build link: build container: made by each build and checked before it starts
build link: relay namespace: made by each build and checked before it starts
```

**Reach between bridges is left to the runtime and its operator.** Neither
the build nor its relay reaches any other network. What the driver does not
change or check is whether another container on the same runtime, one that
is not a build, reaches a build's relay on its guest ports; what such a
container sends there, the relay records as the build's. docker isolates
bridges from one another by default, finch through nerdctl's isolation
plugin, and podman only for networks created with its `isolate` option.
Those rules are in each runtime's firewall, inside its VM on macOS and
Windows, in a form each version changes. Run no other workload beside
builds on a runtime that does not isolate them.

**Natively validated:** finch on macOS, podman machine on Windows, and
docker and podman on Linux, rootful and rootless. Docker Desktop, podman
machine on macOS, and finch on Windows and on Linux are supported by the
same driver but not natively validated. `make build-link`
([Building from source](#building-from-source)) runs the validation's cases
on a host.

## Examples

Build a Dockerfile, with the current directory as its context:
```sh
warden build --guest container:linux --dockerfile Dockerfile
```

A project elsewhere:
```sh
warden build --guest container:linux --dockerfile ./my-project/Dockerfile ./my-project
```

Run a script in an image, with no Dockerfile:
```sh
warden build --guest container:linux --script build.sh --image alpine:3.21
```

Name it once, in `warden.toml`, for `warden build --guest container:linux`:
```toml
[build.driver.container]
dockerfile = "Dockerfile"
```

`warden` resolves what to build before it starts the driver, and refuses a build
that names nothing, a script with no image, and a Dockerfile with no `FROM` image
or `FROM scratch` ([the build
input](https://buildwarden.github.io/buildwarden/guide/configuration.html#the-build-input)).

## The container runtime

The container driver runs one of three runtimes: `finch`, `docker` or
`podman`. The runtime setting takes one of those three names, written as
they are here (lower case, no directory, no `.exe`), or is left unset. The
values are the same wherever the runtime is named. The highest of these
levels that names a runtime is the one in effect:

1. `--runtime`
2. `WARDEN_CTR_CLI`
3. `[driver.container] cli` in the config file, or its old name `[runtime]
   cli` (read until 1.0; see [Renamed keys](https://buildwarden.github.io/buildwarden/guide/configuration.html#renamed-keys))

An empty `--runtime` or `WARDEN_CTR_CLI` is not set, and the next level is
read. `cli = ""` in the file is not set either, and the runtime is detected.

The container driver (`warden-driver-container`) runs the runtime by its
name, which is looked up on `PATH`. A
runtime installed outside `PATH` needs its directory added to `PATH`.

### Detection

When no level names a runtime, BuildWarden probes `finch`, then `podman`,
then `docker`. The first one that is up, its check answering within 3
seconds, is used, by every command, `warden doctor` included. For `docker`
the check is `docker version --format '{{.Server.Version}}'`, and the same
for `podman` (on Linux, where podman has no server, it answers with its own
version): a query that fails or prints no version means the runtime is not
running. For `finch` on macOS and Windows it is `finch vm status`, which
prints the state of finch's VM: `Running` is up, and anything else is not.
`finch version` is not used there: it starts a stopped VM before it
answers. On Linux, finch runs without a VM, and its check is `finch
version`.

A runtime that is up is chosen over starting finch's VM: with finch's VM
stopped and podman or docker running, detection uses that one. Only when
none is up, finch is installed and its VM is stopped is finch the runtime,
and the build starts its VM, unless `start_finch_vm = false` (see [finch's
VM](#finchs-vm)).

When both `docker` and `podman` are installed and running, and finch is not,
`podman` is chosen: detection prefers it, as the open-source, free runtime.
Earlier releases probed `docker` before `podman` and chose `docker` there.
To use `docker`, name it: `--runtime docker`, `WARDEN_CTR_CLI=docker`, or
`cli = "docker"` under `[driver.container]`.

### Which commands check the value

Only a command that runs the container runtime checks the setting, and it
checks the value in effect:

| Command | The runtime setting |
|---------|---------------------|
| `warden build`, `warden shell`, `warden doctor` and `warden clean` with the container driver | checked |
| Every command with a VM driver (`clean` with `qemu` or `vz` no longer removes containers); `setup`; `image prepare` | not read |

So one `warden.toml` can hold the settings of several drivers:
`warden build --driver qemu` does not fail on a `cli` it does not use.
`--runtime` is the container driver's flag: with another driver, or on a
command that selects no driver, it is an unknown flag. A value that a higher
level replaces is not checked either. With an unsupported `cli` in
`./warden.toml`, `warden build --runtime docker` builds with Docker, which is
also the way to build someone else's repository without editing its file.

### A value that is not supported

A value in effect that is not `finch`, `podman` or `docker` is an error. The
command stops before it looks up or runs anything and before it makes an
output directory, a container or a network, and `warden` exits 1. The message
says where the value was set and what to change:

```
[warden] ERROR: [runtime] cli in /src/repo/warden.toml is "dokcer"; the container driver supports finch, podman and docker
  To fix: set it to finch, podman or docker, or remove it; --runtime with one of those replaces it for one command
```

No other value is tried in its place: neither a lower level's nor a detected
runtime.

### A runtime that is not installed or not running

`warden build` and `warden shell` also refuse a runtime that a level names
but that is not on `PATH`. The container driver refuses it before the build
starts: no output directory, container or network is made, and `warden`
exits 1. The message names where the runtime was named, and the fix is to
install it, or to name another:

```
[warden] ERROR: WARDEN_CTR_CLI names the container runtime podman, which is not installed (not found on PATH)
  To fix: install Podman, or set WARDEN_CTR_CLI to another runtime, or unset it
```

A named runtime that is on `PATH` but not running (its VM or daemon is
stopped) is not checked before the build: the build's first call to it, the
engine-version query above with up to 10 seconds, fails, and `warden` exits
1 with the fix to start it. The output directory is left, as after any
failed build:

```
[warden] ERROR: container runtime podman is installed but not running (`podman version --format '{{.Server.Version}}'` failed)
  To fix: start its machine: podman machine start (or podman machine init the first time); warden doctor checks it
```

`warden doctor` asks a named runtime the same query and waits up to 10
seconds. A runtime that is not installed or not running blocks it with the
errors above: it exits 1 and prints no `ok`. Detection is not tried in its
place. finch's VM is the exception: see the next section.

When no level names a runtime, `warden doctor` detects it as a build does,
3 seconds per candidate, so it reports the runtime a build would use. When
detection finds none running, doctor asks each installed one again, in the
same order, waiting up to 10 seconds. The first that answers is running but
too slow for detection, and doctor is blocked with the fix to name it:

```
[warden] ERROR: container runtime podman is running but answered after more than 3 s, so builds skip it
  To fix: name it: --runtime podman, WARDEN_CTR_CLI=podman or [driver.container] cli = "podman"
```

When none answers, detection's own error says that none is running, with
the fix to start it. At most, doctor waits 45 seconds: 3 seconds for each
of the three runtimes and then 10 seconds for each again, 39 seconds, plus
up to 1 second per query for the runtime's CLI to release its output.
finch is asked again only when its `finch vm status` did not answer in
time: a VM whose state finch gave is not slow.

### finch's VM

On macOS and Windows, finch runs its containers in a VM. A build whose
runtime is finch starts its stopped VM, says so, and shows finch's output:

```
[warden] finch's VM is stopped; starting it (finch vm start), as [driver.container] start_finch_vm is true (the default)
INFO[0000] Starting existing Finch virtual machine...
```

The start is the build's first call to finch, after the output directory is
made, whether finch was named or detected (detected only when no other
runtime is up). It has no time limit of warden's own: `finch vm start` ends
when the VM is up or finch gives up, and Ctrl-C stops it. The VM is left
running after the build, as `finch vm start` by hand leaves it.

`start_finch_vm = false` under `[driver.container]` turns that off. The VM
is never started: a named finch fails at the build's first call to it, as
for any runtime that is down, leaving the output directory; a detected one
is refused before the build starts. The message names the setting and the
file:

```
[warden] ERROR: container runtime finch is installed but its VM is not running (`finch vm status`: Stopped)
  To fix: start its VM: finch vm start; a build starts it itself when [driver.container] start_finch_vm is true, and it is false in /src/repo/warden.toml
```

The key has no flag and no environment variable. To avoid finch altogether,
name another runtime. A VM that is not stopped is never started, whatever
the setting says:

```
[warden] ERROR: container runtime finch is installed but has no VM (`finch vm status`: Nonexistent)
  To fix: create it: finch vm init
```

```
[warden] ERROR: container runtime finch's VM did not start (`finch vm start` exit status 1)
  To fix: start it by hand and see finch's error: finch vm start
```

A `finch vm status` that fails, or prints a state other than `Running`,
`Stopped` or `Nonexistent`, is an error that quotes what it printed, with
the fix `check finch: finch vm status`.

`warden doctor` never starts the VM. With the VM stopped and the setting
true (or unset), finch is the runtime a build would start, so doctor reports
it and is not blocked:

```
container runtime: finch
finch's VM is stopped; a build starts it ([driver.container] start_finch_vm is true, the default); to start it now: finch vm start
ok
```

With the setting false it is blocked with the error above, as the build
would fail. A stopped VM whose `finch vm status` answered only doctor's
second, 10-second ask is one a build that names no runtime skips, as for
any runtime too slow for detection, so doctor is blocked with the fix to
name it:

```
[warden] ERROR: container runtime finch answered `finch vm status` (Stopped) after more than 3 s, so builds skip it
  To fix: name it: --runtime finch, WARDEN_CTR_CLI=finch or [driver.container] cli = "finch"; a build that names it starts its VM
```

Docker, podman and finch on Linux, which has no VM, ignore the key.

<!-- TRANSITIONAL(runtime-former-values): this subsection is removed with
     internal/container/runtime_former.go, in the change that prepares 1.0. -->
### A path, or another runtime

Earlier releases ran whatever program the setting named, from every level.
A repository's `warden.toml` could therefore make `warden` run a program of
the repository's own on the host. The setting is now limited to the three
runtimes the container driver supports, and these values stopped working:

| Before | Now |
|--------|-----|
| `--runtime /path/to/docker`, `WARDEN_CTR_CLI=/usr/local/bin/podman`, or `cli = "/opt/homebrew/bin/finch"` in a config file | Refused. Name the runtime, and put its directory on `PATH` |
| `--runtime docker.exe`, `Docker` | Refused. Write `docker` |
| `WARDEN_CTR_CLI=nerdctl`, or another runtime's program | Refused. There is no supported way to use another runtime with the container driver |
| A wrapper script, by path or by name, that only sets variables and then runs a supported runtime (`docker-ci` setting `DOCKER_HOST`) | Refused. Name the runtime and set the wrapper's variables (`DOCKER_HOST`, `DOCKER_CONTEXT`, `CONTAINER_HOST`) in the environment |
| A wrapper that does anything else: `sudo docker`, `podman --remote`, `nerdctl --namespace`, a script that picks a runtime | Refused. There is no supported replacement |
| `cli = "./tools/docker"` or `cli = "sh"` in a project's `warden.toml` | Refused. This is the hole the limit closes |

A value in one of these forms gets a message that says what to change in
place of the list of supported values: a supported runtime in another letter
case or with `.exe`, a path to one, `nerdctl`, and a path to any other
program. For example:

```
[warden] ERROR: WARDEN_CTR_CLI is "/opt/homebrew/bin/docker"; the container runtime is named, not given as a path
  To fix: set WARDEN_CTR_CLI to docker; warden looks docker up on PATH, so if it is installed outside PATH, add its directory to PATH
```

A wrapper named without a path cannot be told from a typing error and gets
the error of the section above.

The container driver runs the runtime by its name with `warden`'s arguments
and nothing else, so a wrapper that added `sudo` or arguments has nothing to
move to: the runtime has to be reachable by its name alone. For `nerdctl`,
Finch is the supported runtime built on it. A file named `docker` on your own
`PATH` that runs something else is run as `docker`; that arrangement is
neither tested nor supported.

## Building from source

In this repository (`EXE` is `.exe` on Windows):

| Command | What it does |
|---|---|
| `make build` | `make assets`, then `dist/warden-driver-container$(EXE)`, version `dev`, with that file embedded |
| `make assets` | the driver's guest file: `warden-io` for Linux, from the BuildWarden version `go.mod` pins, in `internal/container/guestfiles/`, untracked |
| `make test-assets` | checks what the driver embeds, after `make build` |
| `make warden` | `dist/warden$(EXE)`, built without cgo from the BuildWarden version `go.mod` pins |
| `make driver-conformance [DRIVER=...] [DRIVER_CONFORMANCE_FLAGS=...]` | builds `dist/driver-conformance$(EXE)` at the same pin and runs it against `DRIVER`, by default `dist/warden-driver-container$(EXE)`, its exit code passed on; with no flags it is the qualification tier |
| `make build-link [RUNTIME=<finch\|docker\|podman>] [BUILD_LINK_OUT=<dir>]` | builds both and runs the [build link](#the-build-link)'s cases with the host's runtime (`RUNTIME`, else the one a build would use): one line per case, `<case> <what> : pass\|fail\|not run (<why>; <why it may be skipped>)`, the evidence under `BUILD_LINK_OUT` (default `dist/build-link/<UTC time>/`). A case not run passes only when the platform cannot run it by its nature (`4-engine` with finch, which has no remote engine; `1s` and `2s` on Windows, which has no `script(1)`) or `BUILD_LINK_ALLOW_SKIP` names it (case ids, separated by spaces or commas; one that names no case stops the run), as CI's job does for what its runner cannot run; a native host never sets it. Any other case not run fails, with its reason (no `script(1)` on Linux or macOS, no IPv6 for an IPv6 fault). It exits 0 when no case fails, and `make`'s 2 on any failure, its `Error <code>` line naming the program's code: 1 when a case failed, 2 when it could not start. It refuses to run with a `warden-driver-container` on `PATH` |
| `make test`, `make lint`, `make tidy`, `make clean` | the tests, the linters, `go mod tidy`, and removing `dist/` and the guest file |

`warden` finds a driver on `PATH` first, then beside itself, so `make build`
and `make warden` put a pair side by side that runs as a release would,
unless another `warden-driver-container` is on `PATH`.

The driver takes `warden-io` from itself and looks nowhere else: not beside
itself, and not in a source tree. One built without it, by a plain `go build`,
refuses every build and `doctor`:

```
[warden] ERROR: this warden-driver-container was built without its guest files
  To fix: build it with 'make build' in buildwarden-driver-container, which embeds them
```

No target sets a version: every build is `dev`. The [relay](#the-relay) is a
release's in every driver. The two helper images, the namespace holder and the
network isolation sidecar, are images a release publishes and its driver names
by digest. A driver built here names none, and makes both: from its embedded
Containerfiles, tagged by content hash, with the holder's program compiled from
`cmd/warden-pause`, for Linux on the host's architecture, without cgo. It
compiles that in the source
tree it was built from: the first directory above its own executable whose
`go.mod` declares `module github.com/buildwarden/buildwarden-driver-container`.
The working directory is never looked at, so a repository being built is
never compiled. Such a driver outside its tree fails before it downloads or
builds anything, naming what it was building:

```
[warden] ERROR: holder image: building ./cmd/warden-pause from source: /usr/local/bin/warden-driver-container (version dev) is not inside a buildwarden-driver-container source tree
  To fix: run 'make build' in the container driver's source tree (buildwarden/buildwarden-driver-container) and use its dist/warden-driver-container
```

The BuildWarden version is one commit, moved by one change:
`go get github.com/buildwarden/buildwarden@<commit>`, then `make tidy`.

## Reporting a defect

The driver's `describe` names
`https://github.com/buildwarden/buildwarden-driver-container/issues/new` as
its `bug_url`: `warden` prints it with a defect of the driver's, and a
build's record of the driver keeps it.
