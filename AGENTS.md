# AGENTS.md

Context for AI agents working in this repository. It is a map, not a
rulebook: each rule lives in one of the places it points to.

This is the BuildWarden container driver's repository
(`buildwarden/buildwarden-driver-container`), a component of the
componentization program. It holds `warden-driver-container`, the driver
`warden` runs by default: its own binary, speaking the driver contract
(seam 9), built on the kit, the packages of `github.com/buildwarden/buildwarden`
it imports at the commit `go.mod` pins. It moved here from
`buildwarden/buildwarden`, whose copy is frozen: the driver is developed here.

## Where things are

| You need | Read |
|---|---|
| What a user sees: the runtime and its selection, finch's VM, concurrent builds, the messages, building from source, `bug_url` | [`docs/guide.md`](docs/guide.md) |
| How the driver works, as pseudocode | [`docs/how-it-works.md`](docs/how-it-works.md) |
| The commands | `make build` (`dist/warden-driver-container`, with its guest file embedded), `make test-assets` (what it embeds), `make warden` (`dist/warden` at the pin), `make driver-conformance`, `make build-link` (the build link's native cases), `make test`, `make lint`, `make tidy`, `make clean`; [`Makefile`](Makefile), and the guide's "Building from source" |
| The code | [`internal/container`](internal/container) (the driver; its support images' Containerfiles under `images/`; in `guestfiles/` the `warden-io` it embeds, written there untracked by `make assets`, which `make build` runs, and found nowhere else), [`cmd/warden-driver-container`](cmd/warden-driver-container) (its `main`, and the contract's static tier as a test), [`cmd/warden-pause`](cmd/warden-pause) (the namespace holder's program), [`tools/build-link`](tools/build-link) (`make build-link`, and the probe it gives each build) |
| The driver contract, the bootstrap model and the standards (GLOBAL-, UX-, TEST-, BOOT-, FLOW- rules), until they move here; the paths the code's comments name (`specs/`, `docs/development/`) are there | [`buildwarden/buildwarden`](https://github.com/buildwarden/buildwarden): `specs/driver-contract/v1.md`, `docs/development/` |
| The program: where it ends, the seams, the phases | `docs/program/componentization.md` in [`buildwarden/buildwarden-ai-workflow`](https://github.com/buildwarden/buildwarden-ai-workflow) |
| How work is designed, queued, reviewed and merged | `LOOP.md` in [`buildwarden/buildwarden-ai-workflow`](https://github.com/buildwarden/buildwarden-ai-workflow); this repository's profile is [`loop-profile.yaml`](loop-profile.yaml) |

## Working here

- `program/componentization` is the program trunk. It moves only by merged
  pull requests: no agent pushes to it, force-pushes it or deletes it, and
  the same holds for `main`. No agent creates a tag.
- Before pushing: `make lint` (and `GOOS=darwin make lint`, `GOOS=windows
  make lint` for the build-tagged files you touched) and `make test`. `make
  test` runs the contract's static tier against the driver, with a fake
  runtime and with none; CI also runs the suite's lifecycle tier with Docker,
  the driver alone in a directory included, and `make test-assets` after
  `make build`.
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
other `warden-driver-container` on `PATH`. It first runs `make build` and
`make warden` there, and `make build` in a `buildwarden/buildwarden` worktree
at the kit pin (`go list -m github.com/buildwarden/buildwarden` names it), for
the cases that compare with the frozen copy. `macos-any` needs none of this
set-up: its two commands are its whole run. The cases are the item's
design's "Tests"; every command, exit code and line of evidence is recorded.
`warden` looks for no Dockerfile, so each build names what it builds: `--guest
container:linux` with `--dockerfile <file>`, or with `--script <file> --image
<image>`.

- **`macos-finch`**: finch with its VM running (the profile's check). The
  driver's cases: `dist/warden driver list` and `doctor`; the one-file cases,
  below; a default build
  that fetches over HTTPS, its ledger verified and its `driver.json` naming
  the driver found beside warden; `warden shell` under `script(1)` and its
  exit codes; the relay's cases, below; the input's cases, below;
  SIGINT, SIGTERM and the driver or warden killed mid-build, leaving nothing
  that `warden clean` does not remove; runtime selection by `--runtime`,
  `WARDEN_CTR_CLI` and `[driver.container] cli`, and finch's VM stopped with
  `start_finch_vm` true and false; and `make driver-conformance
  DRIVER_CONFORMANCE_FLAGS="--driver-arg=--runtime=finch --base-image
  alpine:3.20 --skip shell"`.
- **`macos-any`**: what CI does not run, as it has no macOS job: `make build`
  and `make test`, each exiting 0. It needs no container runtime.
- **`container-any`**: the machine's own runtime, docker or podman (`.exe`
  names on Windows): `driver list` and `doctor`, a default build, the
  one-file cases, the relay's and the input's cases, below, the interruptions (on Windows, Ctrl-C and the driver or warden killed), and
  `make driver-conformance` with that runtime and `--skip shell`.
- **`linux-any`**: a Linux machine with docker and podman, each rootful and
  rootless: the `container-any` cases with each configuration it has, each
  run naming its configuration in the evidence.

The one-file cases, on each host but `macos-any`, after a default build with
`dist/`'s driver, which leaves the two helper images on the machine:

1. The driver alone. Build it with the helper images named, as a release's is,
   into an empty directory with no source tree above it, from the worktree,
   where `<holder>` and `<netns>` are the `name:tag` of `warden-holder` and
   `warden-netns` in the runtime's `image ls`:

   ```sh
   P=github.com/buildwarden/buildwarden-driver-container/internal/container
   go build -tags guestfiles -ldflags "-X $P.holderImageRef=<holder> \
     -X $P.netnsImageRef=<netns>" -o <dir>/ ./cmd/warden-driver-container
   ```

   Copy `dist/warden` into another such directory. With `<dir>` first on
   `PATH`, and no `go` there: `driver list` names that copy, `doctor` ends
   with `ok`, and a `FROM alpine:3.20` build passes with `warden inspect`. Its
   `driver.json` names that copy, `<dir>` still holds one file, and no helper
   image was built.
2. The same build with a junk file `warden-io` beside the driver: it passes.
3. `dist/`'s own driver, copied alone into an empty directory: a build is
   refused, naming `./cmd/warden-pause` and the fix to use the source tree's
   `dist/`, before the relay is asked for: only a release's driver, or one
   built as in 1, runs alone.
4. A driver made by plain `go build ./cmd/warden-driver-container`: `doctor`
   and a build are refused with `this warden-driver-container was built
   without its guest files` and its fix, and no container is made.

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
   nothing else, then `alpine:3.20`, an image with no entry point, which fails
   with `the relay (alpine:3.20) cannot be run` and a fix that names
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

On each host but `macos-any`, a case run again with buildwarden's warden and driver at the
pin gives the same outcome and messages, apart from paths, build IDs,
digests, the bug address and the relay: the frozen copy runs the Go relay,
builds it from source and reads none of the relay's three keys, and it
compiles its `warden-io`; its messages call the relay image's variable
`WARDEN_IMAGE`, though `warden` takes only `WARDEN_RELAY_IMAGE`. So the relay's
and the one-file cases are not run with it. A case that cannot run (no runtime, a stopped
VM the case does not start) gives the step back with the reason; the session
changes nothing on the machine but the runtime's containers, networks and
images that the cases make and `warden clean` removes.
