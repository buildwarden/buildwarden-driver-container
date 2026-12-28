# AGENTS.md

Context for AI agents working in this repository. It is a map, not a
rulebook: each rule lives in one of the places it points to.

This is the repository of BuildWarden's container drivers
(`buildwarden/buildwarden-driver-container`), a component of the
componentization program. It holds `finch`, `podman` and `docker`, one driver
for each container runtime: one program, `cmd/warden-driver-container`, that is
the driver its file is named for, speaking the driver contract
(seam 9), built on the kit, the packages of `github.com/buildwarden/buildwarden`
it imports at the commit `go.mod` pins. It moved here from
`buildwarden/buildwarden`, which still builds a frozen copy of what it was before,
one driver named `container`, "the old copy": the drivers are developed here.

## Where things are

| You need | Read |
|---|---|
| What a user sees: the runtimes, a driver's name, finch's VM, concurrent builds, the messages, building from source, `bug_url` | [`docs/guide.md`](docs/guide.md) |
| How the driver works, as pseudocode | [`docs/how-it-works.md`](docs/how-it-works.md) |
| The commands | `make build` (`dist/warden-driver-finch`, `-podman` and `-docker`, the same bytes, with their guest file embedded), `make test-assets` (what it embeds), `make warden` (`dist/warden` at the pin), `make driver-conformance` and `make build-link` (the build link's native cases), each with `RUNTIME=finch\|podman\|docker`, `make test`, `make lint`, `make tidy`, `make clean`; [`Makefile`](Makefile), and the guide's "Building from source" |
| The code | [`internal/container`](internal/container) (the driver; its support images' Containerfiles under `images/`; in `guestfiles/` the `warden-io` it embeds, written there untracked by `make assets`, which `make build` runs, and found nowhere else), [`cmd/warden-driver-container`](cmd/warden-driver-container) (its `main`, and the contract's static tier as a test), [`cmd/warden-pause`](cmd/warden-pause) (the namespace holder's program), [`tools/build-link`](tools/build-link) (`make build-link`, and the probe it gives each build) |
| How the drivers are released: tags, a release's files and images, a dry run, the source attached | [`docs/releasing.md`](docs/releasing.md); `.github/workflows/release.yml`, whose steps common to every driver are the kit's `driver-release`; [`tools/statement`](tools/statement), what `describe` states for a host whose file cannot run where it is built; [`tools/netns-image`](tools/netns-image), the source of what is in the network isolation image, which moves with its packages |
| The driver contract, the bootstrap model and the standards (GLOBAL-, UX-, TEST-, BOOT-, FLOW- rules), until they move here; the paths the code's comments name (`specs/`, `docs/development/`) are there | [`buildwarden/buildwarden`](https://github.com/buildwarden/buildwarden): `specs/driver-contract/v1.md`, `docs/development/` |
| The program: where it ends, the seams, the phases | `docs/program/componentization.md` in [`buildwarden/buildwarden-ai-workflow`](https://github.com/buildwarden/buildwarden-ai-workflow) |
| How work is designed, queued, reviewed and merged | `LOOP.md` in [`buildwarden/buildwarden-ai-workflow`](https://github.com/buildwarden/buildwarden-ai-workflow); this repository's profile is [`loop-profile.yaml`](loop-profile.yaml) |

## Working here

- `program/componentization` is the program trunk. It moves only by merged
  pull requests: no agent pushes to it, force-pushes it or deletes it, and
  the same holds for `main`. No agent creates a tag.
- Before pushing: `make lint` (and `GOOS=darwin make lint`, `GOOS=windows
  make lint` for the build-tagged files you touched) and `make test`. `make
  test` runs the contract's static tier against the driver, under each
  of its three names, with a fake
  runtime and with none; CI also runs the suite's lifecycle tier and the build
  link's cases with `docker` and with `podman`, the driver alone in a directory
  included, a build that names no driver and must use `podman`, and `make test-assets` after
  `make build`. A pull request labelled `release` also gets a dry run of the
  release, which on Linux builds with the release's own file and images.
- The kit pin is one commit of `buildwarden/buildwarden`, moved by one
  ordinary change: `go get github.com/buildwarden/buildwarden@<commit>`, then
  `make tidy`. `go.mod` names the executor, `warden` and
  `driver-conformance` as tools, so all of them build at that pin. A package
  the driver needs that the kit does not export is a change to
  `buildwarden/buildwarden` first.
- The relay is not built here. A build runs the release that
  `defaultRelaySource` in [`internal/container/relay.go`](internal/container/relay.go)
  pins, one URL, moved by one ordinary change that the guide's "The relay"
  follows.
- A change to the driver's flow updates `docs/how-it-works.md`, and one to
  what a user sees updates `docs/guide.md`, in the same change (FLOW-15,
  UX-01).
- The holder and the iptables sidecar are trusted code (the holder runs
  before isolation, the sidecar `--privileged`), and a dev driver compiles
  and runs code from its source tree: a change under the profile's
  `triggers.security` is Jeff's review.
- Agent sessions are recorded only to `buildwarden/buildwarden-sessions`
  (FLOW-18): `.entire/settings.json` names it, and the `sessions-private`
  check enforces it.

## How each host validates

A native session works in the item's worktree, at the pushed head, with no
other `warden-driver-finch`, `-podman`, `-docker` or `-container` on `PATH`. It
first runs `make build` and
`make warden` there, and `make build` in a `buildwarden/buildwarden` worktree
at the kit pin (`go list -m github.com/buildwarden/buildwarden` names it), whose
`dist/` has the old copy beside its `warden`. The old copy's cases, below, run
that `warden`, with this worktree's `dist/` first on `PATH` for the three. `macos-any` needs none of this
set-up: its two commands are its whole run. The cases are the item's
design's "Tests"; every command, exit code and line of evidence is recorded.
`warden` looks for no Dockerfile, so each build names what it builds: `--guest
container:linux` with `--dockerfile <file>`, or with `--script <file> --image
<image>`. `--driver <name>` names the runtime, one of `finch`, `podman` and
`docker`; a build names it unless a case says otherwise. Every case takes its
base image from `public.ecr.aws/docker/library`, Amazon's copy of Docker Hub's own
images: each build pulls its image again, and Docker Hub allows an address 100
anonymous pulls an hour, which one round uses up. CI stays on
Docker Hub. The evidence keeps `driver list`, `driver which --guest container:linux --json` and each
`driver.json`.

- **`macos-finch`**: finch with its VM running (the profile's check). The
  driver's cases: `dist/warden driver list` and `doctor --driver finch`; the
  one-file cases, below; a build with `--guest container:linux` and no driver named
  that fetches over HTTPS, uses finch and says so, its ledger verified and its
  `driver.json` naming the driver found beside warden; `warden shell` under `script(1)` and its
  exit codes; the relay's cases, below; the input's cases, below; a release's
  file, below, when the pull request has the label `release`;
  SIGINT, SIGTERM and the driver or warden killed mid-build, leaving nothing
  that `warden clean` does not remove; the names' cases and
  the old copy's, below; finch's VM stopped, where `[driver.finch] start_vm` unset
  starts it, false stops the build with the error, and `doctor --driver finch`
  starts nothing; `make driver-conformance RUNTIME=finch
  DRIVER_CONFORMANCE_FLAGS="--base-image public.ecr.aws/docker/library/alpine:3.20 --skip shell"`; and `make
  build-link RUNTIME=finch`.
- **`macos-any`**: what CI does not run, as it has no macOS job: `make build`
  and `make test`, each exiting 0. It needs no container runtime.
- **`container-any`**: each runtime the machine has, docker or podman, by its
  driver's name (`.exe` files on Windows): `driver list`, `doctor`, a build and
  its `inspect`, `clean`, the one-file cases, a release's file as above, the relay's, the input's, the names'
  and the old copy's cases, below, the interruptions (on Windows, Ctrl-C and the
  driver or warden killed), and `make driver-conformance`, with
  `DRIVER_CONFORMANCE_FLAGS="--base-image public.ecr.aws/docker/library/alpine:3.20 --skip shell"`, and `make
  build-link`, each with that `RUNTIME`.
- **`linux-any`**: a Linux machine with docker and podman, each rootful and
  rootless: the `container-any` cases with each configuration it has, each
  run naming its configuration in the evidence.

The one-file cases, on each host but `macos-any`, `<rt>` being the runtime, after a
build with `dist/`'s driver, which leaves the two helper images on the machine:

1. The driver alone. Build it with the helper images named, as a release's is,
   into an empty directory with no source tree above it, from the worktree,
   where `<holder>` and `<netns>` are the `name:tag` of `warden-holder` and
   `warden-netns` in the runtime's `image ls`:

   ```sh
   P=github.com/buildwarden/buildwarden-driver-container/internal/container
   go build -tags guestfiles -ldflags "-X $P.holderImageRef=<holder> \
     -X $P.netnsImageRef=<netns>" -o <dir>/warden-driver-<rt> ./cmd/warden-driver-container
   ```

   Copy `dist/warden` into another such directory. With `<dir>` first on
   `PATH`, and no `go` there: `driver list` names that copy, `doctor --driver <rt>` ends
   with `ok`, and a `FROM public.ecr.aws/docker/library/alpine:3.20` build passes with `warden inspect`. Its
   `driver.json` names that copy, `<dir>` still holds one file, and no helper
   image was built.
2. The same build with a junk file `warden-io` beside the driver: it passes.
3. `dist/`'s own driver, copied alone into an empty directory: a build is
   refused, naming `./cmd/warden-pause` and the fix to use the source tree's
   `dist/`, before the relay is asked for: only a release's driver, or one
   built as in 1, runs alone.
4. A driver made by plain `go build -o <dir>/warden-driver-<rt>
   ./cmd/warden-driver-container`: `doctor` and a build are refused with `this
   container driver was built without its guest files` and its fix, and no
   container is made.

A release's file, on `macos-finch` and `container-any`, from the artifact `release`
of the dry run at the pushed head, downloaded as
[`docs/releasing.md`](docs/releasing.md), "A dry run", says. `<file>` is
`release/warden-driver-container-<os>-<arch>`, `.exe` on Windows, for the machine:

1. For each of `finch`, `podman` and `docker`, `go tool driver-release check
   release/registry-entry-<name>-<os>-<arch>.json <file>` passes and says that
   `describe was run`. On a Mac this is what holds the entries made on Linux.
2. Copied alone into an empty directory as `warden-driver-<rt>`, `<file>` passes `make
   driver-conformance DRIVER=<it> DRIVER_CONFORMANCE_FLAGS="--tier static"`. For the
   Mac's file this is the only run of the static tier.
3. With that directory first on `PATH`: `driver list` shows it, version
   `0.0.0-dryrun`, and `doctor --driver <rt>` ends with `ok`. A build with it fails
   as it pulls `ghcr.io/buildwarden/holder@sha256:<digest>`, which no dry run
   pushes; it builds no image in its place and leaves no container or network.
4. A build with a helper image pulled by digest, as a release's are: `make build
   VERSION=0.0.0-native HOLDER_IMAGE=<published> NETNS_IMAGE=<netns>`, `<netns>` as in
   the one-file cases and `<published>` this image for both architectures, whose
   program is the same as here:
   `ghcr.io/buildwarden/holder@sha256:c0abf7ad061cc7f010650ac3dd39f0abc1e075b595ed6086f5e1f5de294245d3`
   (buildwarden's v0.7.0-dev.10). The runtime's `image ls` has no `<published>`
   before it. The build passes, with `warden inspect`, and a second one pulls
   nothing. Then `make build` again, for the cases that follow.

The names' cases, on each host but `macos-any`, once:

1. `--driver` with a runtime that is not installed, where there is one, else with
   a `PATH` that lacks it: refused, naming the program and the guide's
   "Requirements", with no output directory made;
2. the driver's file as `warden-driver-container`, first on `PATH`, with `--driver
   container`: refused, saying the three names;
3. an old setting refused before anything is made, with what to write:
   `WARDEN_CTR_CLI`, `[driver.container] relay_image`, and `--runtime`;
4. an installed runtime stopped, where the session may stop it: the build that
   names it stops with the error that says how to start it or choose another, and
   no other runtime is tried.

The old copy's cases, on each host but `macos-any`, once:

1. `--driver container` builds with the old copy, and with its `--runtime`;
2. with a build of the old copy and one of a new driver running on one runtime,
   `clean --driver container` and `clean --driver <rt>` each leave both to finish.

The relay's cases, on each host but `macos-any`, each a build of a few steps
unless it says otherwise:

1. nothing set, over HTTP and HTTPS and with an artifact, twice: the first
   downloads the relay and builds its image, the second prints neither line;
   `warden inspect` finds every signature valid, and `relay.log` names the
   pinned version. A machine that has built before starts without the
   `relay` directory in warden's cache directory and without the
   `warden-relay-image` image, and removes only those: `warden clean --cache`
   would also delete the VM drivers' prepared images;
2. `relay_source` naming a relay binary on the machine, then a directory that
   holds a release, with `relay_verify = "manifest"`;
3. `relay_image` naming an image built on the machine with the guide's
   Containerfile, then a reference that does not exist, which fails and tries
   nothing else, then `public.ecr.aws/docker/library/alpine:3.20`, an image with no entry point, which fails
   with `the relay (public.ecr.aws/docker/library/alpine:3.20) cannot be run` and a fix that names
   `relay_image`. The evidence has the exit code of the runtime's own `run`
   for it: the driver takes 126 and 127 for this failure, as docker and
   podman give, and finch's 1 with the OCI runtime's words for a failed
   exec, as finch gives no other code;
4. `relay_image` with `relay_source`, refused before anything is created, and
   `relay_image = "dev"`, refused the same way.

The input's cases, on each host but `macos-any`, small builds:

1. `--dockerfile`; and `--script` with `--image`, in a directory with no
   Containerfile anywhere;
2. `WARDEN_RELAY_IMAGE` naming an image that does not exist: the build fails at
   the relay, naming the variable;
3. `WARDEN_IMAGE` set and `--dockerfile`: the `input:` line says `not used:
   WARDEN_IMAGE`, and the default relay runs;
4. refused with no output directory made: `--script` alone, `--image` alone, and
   nothing named in a directory that holds a `Dockerfile` and a `build.sh`.

On each host but `macos-any`, a case run again with the old copy, `--driver
container --runtime <rt>`, gives the same outcome: the exit code, what is built and
what is left. Its messages differ, as it is a driver of another name and settings.
It runs the Go relay, builds it from source, reads none of the relay's three keys,
and compiles its `warden-io`, so the relay's, the one-file and the names' cases are
not run with it. A case that cannot run (no runtime, a stopped
VM the case does not start) gives the step back with the reason; the session
changes nothing on the machine but the runtime's containers, networks and
images that the cases make and `warden clean` removes.
