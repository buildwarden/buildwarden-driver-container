# The container drivers

`finch`, `podman` and `docker` are BuildWarden's container drivers: one driver
for each container runtime. They are one program, and a file of it is the driver
it is named for: `warden-driver-finch`, `warden-driver-podman` or
`warden-driver-docker`. This guide is their part of BuildWarden's
[documentation](https://buildwarden.github.io/buildwarden/), which has the
rest: installing `warden`, the configuration file, the CLI and the other
drivers. [How it works](how-it-works.md) has the driver's flow as pseudocode.

`--driver finch`, `--driver podman` or `--driver docker`

A container driver runs builds in an unprivileged OCI container on a
network of its own. The relay runs as a sidecar container, and a privileged
init container applies the rules of the build's and the relay's network
namespaces. Each build checks its [build link](#the-build-link) before it
starts.

`container` was one driver before it became these three. From v0.7.0-dev.11 on,
`warden` refuses that name wherever a driver is named, and says to name one of
the three. Its releases before that one come with a file of the old driver,
`warden-driver-container`, which this guide is not about.

## Requirements

- The container runtime the driver is named for, installed and on `PATH`:
  - `finch`: [Finch](https://github.com/runfinch/finch), `brew install --cask
    finch && finch vm init` on macOS
  - `podman`: [Podman](https://podman.io/), with a machine on macOS and Windows:
    `podman machine init`
  - `docker`: [Docker](https://docs.docker.com/get-docker/)
- Works on: macOS, Linux, Windows — any platform with a container runtime
- Access to GitHub for the [relay](#the-relay)'s release, or a mirror of it
- Access to `ghcr.io` for a release's two [helper images](#the-helper-images)
- `warden` v0.7.0-dev.10 or later. That one runs these drivers when you name one, but
  does not download or pick one by itself, and passes over `WARDEN_CTR_CLI` and
  `[driver.container]`, which only [the old
  driver](#settings-of-the-old-container-driver) read, in silence; v0.7.0-dev.11 does
  the first two and refuses such a setting

No additional setup is needed beyond the container runtime. The
driver is one file: `warden-io`, which it puts into every build container, is
embedded in it. A release's driver can be copied anywhere by itself, under its own
name; one built from source still needs its source tree for a helper image
([Building from source](#building-from-source)).

### Installing a driver

From v0.7.0-dev.11 on, `warden` downloads the driver a build needs and does not
find, from [BuildWarden's driver registry](https://buildwarden.github.io/buildwarden/guide/configuration.html#driver-registries).
For a container guest with no driver named, that is the first of `finch`, `podman`
and `docker` whose program is on `PATH`. To install one ahead of that:

```sh
warden driver install podman
warden driver list               # podman: installed
warden doctor --driver podman
```

v0.7.0-dev.10 downloads no driver by itself and knows no registry, so name
BuildWarden's in the first of these commands, and name the driver in each build, as
`--driver podman`:

```sh
WARDEN_REGISTRIES=https://buildwarden.github.io/buildwarden-registry warden driver install podman
```

In PowerShell, set the variable first: `$env:WARDEN_REGISTRIES =
'https://buildwarden.github.io/buildwarden-registry'`.

### From a release

By hand, with no Go, take your host's file from the
[releases](https://github.com/buildwarden/buildwarden-driver-container/releases), and
the registry entry of the driver you want, which has the file's digest:

| Host | `host` below |
|---|---|
| macOS on Apple silicon | `darwin-arm64` |
| macOS on Intel | `darwin-amd64` |
| Linux on x86-64 | `linux-amd64` |
| Linux on arm64 | `linux-arm64` |
| Windows on x86-64 | `windows-amd64` |

On macOS and Linux, with `runtime` one of `finch`, `podman` and `docker`:

```sh
version=v1.0.0-dev.2
host=darwin-arm64
runtime=podman
base=https://github.com/buildwarden/buildwarden-driver-container/releases/download/$version
curl -fLO $base/warden-driver-container-$host
curl -fLO $base/registry-entry-$runtime-$host.json
grep "sha256:$(shasum -a 256 warden-driver-container-$host | cut -d' ' -f1)\"" registry-entry-$runtime-$host.json
```

The last line prints the entry's `location` when the file has the digest there,
and nothing when it has not (`sha256sum` does as well as `shasum -a 256`). The
digest shows that the file is the one released, not who made it: nothing is
signed. Then save the file under the driver's name beside `warden`, or in a
directory on `PATH`. `warden` looks on `PATH` first, then among the drivers it
installed, then beside itself. For a second runtime, copy it again under that name:

```sh
chmod +x warden-driver-container-$host
mv warden-driver-container-$host "$(dirname "$(command -v warden)")/warden-driver-$runtime"
warden driver list
warden doctor --driver $runtime
```

On Windows, in PowerShell:

```powershell
$version = 'v1.0.0-dev.2'
$runtime = 'podman'
$base = "https://github.com/buildwarden/buildwarden-driver-container/releases/download/$version"
curl.exe -fLO "$base/warden-driver-container-windows-amd64.exe"
curl.exe -fLO "$base/registry-entry-$runtime-windows-amd64.json"
$sum = (Get-FileHash warden-driver-container-windows-amd64.exe).Hash.ToLower()
Select-String -SimpleMatch "sha256:$sum" "registry-entry-$runtime-windows-amd64.json"
```

`Select-String` prints the `location` line when the digest is right. Then save the
file as `warden-driver-podman.exe`, or the name of your runtime, beside `warden.exe`
or in a directory on `PATH`.

A Mac refuses to run the file when a browser downloaded it, as it is not
notarized. One that `curl` downloaded runs. No build has been run on an Intel Mac.

### The helper images

A release's driver runs two images besides the relay's: the namespace holder,
`ghcr.io/buildwarden/holder`, and the network isolation sidecar,
`ghcr.io/buildwarden/netns`. It names each by digest and takes no other, so the
images are always those its release published. The first build pulls them, for the
machine's architecture, and the runtime keeps them. The sidecar holds programs of
Alpine Linux; each release's page has their licences and their source. A driver
[built from source](#building-from-source) names none and makes both.

### A larger VM

Heavy builds (PyTorch, for example) need a larger runtime VM on macOS. For Finch,
in `~/.finch/finch.yaml`:

```yaml
cpus: 6
memory: 16GiB
datadisk: 150GiB
```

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
`https://github.com/buildwarden/buildwarden-relay/releases/download/v1.0.0-dev.2/`.
The first build downloads its Linux binary for this machine's architecture
and makes a small image of it, which holds the binary and nothing else:

```text
[warden] Downloading relay 1.0.0-dev.2 from https://github.com/buildwarden/buildwarden-relay/releases/download/v1.0.0-dev.2/
[warden] Building relay image: warden-relay-image:7a049bd60174cd5ed9f7ec349ddfaf2e5c5862b38bc288b3ec94878cf44a47d4
```

Later builds use both again and print neither line; each still reads the
release's manifest, so it needs the source. The binary is kept in warden's
cache directory, which `warden clean --cache` empties. The image is named by
its content and kept by the runtime, like the driver's other images: `warden
clean` leaves it, and the runtime's own `image rm` removes it.

This release takes `[relay] trailing_download_timeout_seconds`, how long the
relay waits, when a build completes, for downloads still running
([Configuration](https://buildwarden.github.io/buildwarden/guide/configuration.html#downloads-still-running-when-a-build-completes-relay-trailing_download_timeout_seconds)).
With the binary of one older than 1.0.0-dev.1 in `relay_source`, a build that sets
it stops at the claim. A whole release that old is refused in every build, as the
driver reads its manifest: that names a mode, `host`, which a relay's release no
longer has.

### Another release, a mirror, or your own relay

The three common keys, in the driver's own table, such as
`[driver.podman]`, or in `[driver]`, say where
the release comes from, what is taken of it and what is checked:

```toml
[driver.podman]
relay_source = "https://mirror.example/relay/v1.0.0-dev.2/"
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
[driver.podman]
relay_source = "/home/ana/relay_linux_amd64"
```

### Naming an image

`relay_image` in the driver's own table, or `WARDEN_RELAY_IMAGE`, which replaces
it for whichever of the three drivers runs, names an image to run in place of a
release. (`WARDEN_IMAGE`, which was that variable, now names the image a build's
script runs in.)

```toml
[driver.podman]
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
stops the build, and nothing else is tried.

Each relay release from v1.0.0-dev.1 on publishes its image, for both architectures,
as `ghcr.io/buildwarden/relay` under the release's own tag:

```toml
[driver.podman]
relay_image = "ghcr.io/buildwarden/relay:v1.0.0-dev.2"
```

The other tags of that package, `latest` and those that start with `v0`, are
BuildWarden's earlier relay, which does not take these arguments and is not
supported.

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

With `warden` v0.7.0-dev.10, name the driver, as `--driver podman`, in place of
`--guest container:linux`: that version runs its old container driver for the guest.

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

Name it once, in `warden.toml`, for every build with the `podman` driver (or as
`[build.guest.linux]`, for every Linux guest):
```toml
[build.driver.podman]
dockerfile = "Dockerfile"
```

`warden` resolves what to build before it starts the driver, and refuses a build
that names nothing, a script with no image, and a Dockerfile with no `FROM` image
or `FROM scratch` ([the build
input](https://buildwarden.github.io/buildwarden/guide/configuration.html#the-build-input)).

## The container runtime

A driver runs the container runtime it is named for, and no other. No flag,
variable or key says which: the driver's name does. So the runtime is chosen as
any driver is, by naming it or by leaving it to `warden`:

```sh
warden build --driver podman --dockerfile Dockerfile
warden build --guest container:linux --dockerfile Dockerfile
```

The second needs `warden` v0.7.0-dev.11 or later. It uses the first of `finch`,
`podman` and `docker` whose driver and program are both installed, or with no driver
installed [downloads](#installing-a-driver) the first whose program is, and says
which:

```text
[warden] driver: finch for container:linux/arm64 (driver: first that fits; guest: --guest)
```

It looks at what is installed, not at what runs: with Podman installed but
stopped and Docker running, it picks `podman`, and the build stops with the error
[below](#a-runtime-that-is-not-installed-or-not-running). `warden driver which
--guest container:linux` shows the choice and why. [How warden picks a
driver](https://buildwarden.github.io/buildwarden/guide/drivers.html#how-warden-picks-a-driver)
has the rest: `[runtime] driver` and `WARDEN_DRIVER`, and a preference list of
your own.

The runtime is run by its name, looked up on `PATH`, with the driver's own
arguments, so whatever it needs beyond its name is set up outside `warden`:

- A runtime installed outside `PATH`: add its directory to `PATH`.
- A context or connection other than the default: set the runtime's own
  variables (`DOCKER_CONTEXT`, `DOCKER_HOST`, `CONTAINER_CONNECTION`,
  `CONTAINER_HOST`) in the environment `warden` runs in. The runtime
  inherits them. They must select an engine on this machine: a remote one
  is refused ([The build link](#the-build-link)).

### The driver's name

The file's name, less `warden-driver-` and, on Windows, `.exe`, is the driver. A
link is the driver its own name says, whatever file it leads to. A file under
another name is no driver, `warden-driver-container` included, and refuses every
command:

```
[warden] driver: this file is the driver finch, podman or docker, by its name, and it is named warden-driver-container
  To fix: name it warden-driver-finch, warden-driver-podman or warden-driver-docker
```

### A runtime that is not installed or not running

A driver you name whose program is not on `PATH` is refused before the build
starts: no output directory, container or network is made, and `warden` exits 1:

```
[warden] ERROR: driver "podman": podman is not on PATH
  To fix: see https://github.com/buildwarden/buildwarden-driver-container/blob/main/docs/guide.md#requirements
```

A runtime that is installed but not running (its VM or daemon is stopped) is not
checked before the build: the build's first call to it, its engine's version, with
up to 10 seconds, fails, and `warden` exits 1. The output directory is left, as
after any failed build. No other runtime is tried in its place:

```
[warden] ERROR: container runtime podman is installed but not running (`podman version --format '{{.Server.Version}}'` failed)
  To fix: start its machine: podman machine start (or podman machine init the first time), or choose another of finch, podman and docker with --driver; warden doctor --driver podman checks it
```

`warden doctor --driver <name>` asks the runtime the same, waiting up to 10
seconds, and is blocked by either: it exits 1 and prints no `ok`. When nothing is
wrong it names the runtime:

```
container runtime: podman
```

finch's VM is the exception to both: see [finch's VM](#finchs-vm).

### Settings of the old container driver

The driver `container` chose its runtime itself, or by `--runtime`, `WARDEN_CTR_CLI`
or `[driver.container] cli`, and read the table `[driver.container]`. These drivers
read none of that. With one of them, `warden` v0.7.0-dev.11 or later refuses
such a setting that is still set, and says what to write in its place:

```
[warden] ERROR: podman does not read the settings of the old container driver:
  WARDEN_CTR_CLI: unset it, and name the runtime as the driver, as --driver docker
  [driver.container] relay_image in /src/app/warden.toml: write it as [driver.podman] relay_image
  To fix: change each as its line says
```

[Settings of the old container
driver](https://buildwarden.github.io/buildwarden/guide/configuration.html#settings-of-the-old-container-driver)
has them all. `[driver.container] start_finch_vm` is now `[driver.finch]
start_vm`.

### Cleaning up

`warden clean` cleans the runtime of the driver it runs: `warden clean --driver
podman` removes what container builds left in Podman, those of the old driver
`container` included. It leaves the builds that are still running, whichever of the
four runs them. With `warden` v0.7.0-dev.10 or older, never clean a runtime that
several users share by `--driver container`: that can remove another user's running
build of `finch`, `podman` or `docker`.

### finch's VM

On macOS and Windows, finch runs its containers in a VM, and the driver checks it
with `finch vm status`, which never starts it (`finch version` would). A build
with the `finch` driver starts its stopped VM, says so, and shows finch's output:

```
[warden] finch's VM is stopped; starting it (finch vm start), as [driver.finch] start_vm is true (the default)
INFO[0000] Starting existing Finch virtual machine...
```

The start is the build's first call to finch, after the output directory is
made. It has no time limit of warden's own: `finch vm start` ends
when the VM is up or finch gives up, and Ctrl-C stops it. The VM is left
running after the build, as `finch vm start` by hand leaves it.

`start_vm` turns that off:

```toml
[driver.finch]
start_vm = false   # never start finch's VM; the default is true
```

The VM is then never started, and the build fails at its first call to finch, as
for any runtime that is down, leaving the output directory. The message names the
setting and the file:

```
[warden] ERROR: container runtime finch is installed but its VM is not running (`finch vm status`: Stopped)
  To fix: start its VM: finch vm start, or choose another of finch, podman and docker with --driver; warden doctor --driver finch checks it; a build starts it itself when [driver.finch] start_vm is true, and it is false in /src/repo/warden.toml
```

The key has no flag that sets it false and no environment variable, and is
finch's alone: `podman` and `docker` do not have it. A VM that is not stopped is
never started, whatever the setting says:

```
[warden] ERROR: container runtime finch is installed but has no VM (`finch vm status`: Nonexistent)
  To fix: create it: finch vm init, or choose another of finch, podman and docker with --driver; warden doctor --driver finch checks it
```

```
[warden] ERROR: container runtime finch's VM did not start (`finch vm start` exit status 1)
  To fix: start it by hand and see finch's error: finch vm start
```

A `finch vm status` that fails, or prints a state other than `Running`,
`Stopped` or `Nonexistent`, is an error that quotes what it printed, with
the fix `check finch: finch vm status`.

`warden doctor --driver finch` never starts the VM. With the VM stopped and the
setting true (or unset), it says that a build starts it and is not blocked:

```
container runtime: finch
finch's VM is stopped; a build starts it ([driver.finch] start_vm is true, the default); to start it now: finch vm start
ok
```

With the setting false it is blocked, as the build would fail. finch on Linux has
no VM: it is checked by its version, as the other two are, and ignores the key.

## Building from source

In this repository (`EXE` is `.exe` on Windows):

| Command | What it does |
|---|---|
| `make build` | `make assets`, then `dist/warden-driver-finch$(EXE)`, `-podman` and `-docker`, the same bytes, version `dev`, with that file embedded, without cgo; `GOOS` and `GOARCH` in the environment build it for another host; removes a `dist/warden-driver-container$(EXE)` that an earlier build left |
| `make assets` | the driver's guest file: `warden-io` for Linux, from the BuildWarden version `go.mod` pins, in `internal/container/guestfiles/`, untracked |
| `make test-assets` | checks what the driver embeds, after `make build` |
| `make warden` | `dist/warden$(EXE)`, built without cgo from the BuildWarden version `go.mod` pins |
| `make driver-conformance RUNTIME=<finch\|podman\|docker> [DRIVER_CONFORMANCE_FLAGS=...]` | builds `dist/driver-conformance$(EXE)` at the same pin and runs it against the driver of `RUNTIME` in `dist/`, its exit code passed on; with no flags it is the qualification tier. `DRIVER=<file>` in place of `RUNTIME` names another file. It stops when neither is set |
| `make build-link RUNTIME=<finch\|podman\|docker> [BUILD_LINK_OUT=<dir>] [BUILD_LINK_IMAGES=<registry path>]` | builds both and runs the [build link](#the-build-link)'s cases with the driver of `RUNTIME`, stopping when it is not set: one line per case, `<case> <what> : pass\|fail\|not run (<why>; <why it may be skipped>)`, the evidence under `BUILD_LINK_OUT` (default `dist/build-link/<UTC time>/`), its base images from `BUILD_LINK_IMAGES` (default `public.ecr.aws/docker/library`, Amazon's copy of Docker Hub's official images). A case not run passes only when the platform cannot run it by its nature (`4-engine` with finch, which has no remote engine; `1s` and `2s` on Windows, which has no `script(1)`) or `BUILD_LINK_ALLOW_SKIP` names it (case ids, separated by spaces or commas; one that names no case stops the run), as CI's job does for what its runner cannot run; a native host never sets it. Any other case not run fails, with its reason (no `script(1)` on Linux or macOS, no IPv6 for an IPv6 fault). It exits 0 when no case fails, and `make`'s 2 on any failure, its `Error <code>` line naming the program's code: 1 when a case failed, 2 when it could not start. It refuses to run with a `warden-driver-<RUNTIME>` on `PATH` |
| `make test`, `make lint`, `make tidy`, `make clean` | the tests, the linters, `go mod tidy`, and removing `dist/` and the guest file |

`warden` finds a driver on `PATH` first, then beside itself, so `make build`
and `make warden` put a pair side by side that runs as a release would,
unless another driver of that name is on `PATH`.

The driver takes `warden-io` from itself and looks nowhere else: not beside
itself, and not in a source tree. One built without it, by a plain `go build`,
refuses every build and `doctor`:

```
[warden] ERROR: this container driver was built without its guest files
  To fix: build it with 'make build' in buildwarden-driver-container, which embeds them
```

A build is version `dev` unless `make build` is given `VERSION`, `HOLDER_IMAGE` and
`NETNS_IMAGE`, together, as [a release](releasing.md) gives them. The
[relay](#the-relay) is a release's in every driver. The two [helper
images](#the-helper-images) are images a release publishes and its driver names
by digest. A driver built without them makes both: from its embedded
Containerfiles, tagged by content hash, with the holder's program compiled from
`cmd/warden-pause`, for Linux on the host's architecture, without cgo. It
compiles that in the source
tree it was built from: the first directory above its own executable whose
`go.mod` declares `module github.com/buildwarden/buildwarden-driver-container`.
The working directory is never looked at, so a repository being built is
never compiled. Such a driver outside its tree fails before it downloads or
builds anything, naming what it was building:

```
[warden] ERROR: holder image: building ./cmd/warden-pause from source: /usr/local/bin/warden-driver-podman (version dev) is not inside a buildwarden-driver-container source tree
  To fix: run 'make build' in the container driver's source tree (buildwarden/buildwarden-driver-container) and use a driver of its dist
```

The BuildWarden version is one release, moved by one change:
`go get github.com/buildwarden/buildwarden@<version>`, then `make tidy`.

## Reporting a defect

The driver's `describe` names
`https://github.com/buildwarden/buildwarden-driver-container/issues/new` as
its `bug_url`: `warden` prints it with a defect of the driver's, and a
build's record of the driver keeps it.
