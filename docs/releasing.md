# Releasing

A tag makes a release, with no other approval. Push one tag at a time:

| Tag | On | Published as | Who can push it |
|---|---|---|---|
| `vX.Y.Z-dev.N`, `vX.Y.Z-rc.N`, N from 1 | `main` | a GitHub pre-release, never marked latest | anyone with write access to this repository |
| `vX.Y.Z` | `main` | a release | only whom the repository's rule `release tags reserved` lets by: an admin of the organization, and the one GitHub app it names |

These are the relay's rules too. A second rule, `tags immutable`, lets nobody
move or delete a tag.

Versions start at 1.0.0: the first pre-release is `v1.0.0-dev.1`.
[`release.yml`](../.github/workflows/release.yml) refuses any other tag, and a
tag on another branch, before it builds anything. The version is the tag's
without its `v`: `make build` with `VERSION`, `HOLDER_IMAGE` and `NETNS_IMAGE` puts
it in the drivers, whose `describe` gives it, and with it the
[guide](guide.md#requirements) at that tag. A build without them is version `dev`.

## What a release holds

| File | What |
|---|---|
| `warden-driver-container-<os>-<arch>` | The drivers, one file for each host: `darwin-amd64`, `darwin-arm64`, `linux-amd64`, `linux-arm64`, and `windows-amd64` with `.exe` |
| `registry-entry-<name>-<os>-<arch>.json` | The entry for a driver registry of each of the file's three names, `finch`, `podman` and `docker`: what its `describe` states, the file's address in the release and its SHA-256 digest. The three of a host name one file |
| `third-party-licenses.txt` | The offer of the source below, then the licence texts of everything in the drivers and the images |
| `warden-driver-container-sources.tar` | The source of everything in the network isolation image, below |

That is 22 files. It also publishes two images, each one index for linux/amd64 and
linux/arm64, under the release's own tag:

| Image | What |
|---|---|
| `ghcr.io/buildwarden/holder:v<version>` | The namespace holder: `cmd/warden-pause`, alone |
| `ghcr.io/buildwarden/netns:v<version>` | The network isolation sidecar: Alpine with iptables and nftables |

The drivers name both by digest and never by tag. The packages are older than this
repository's releases: up to v0.7.0-dev.10, `buildwarden/buildwarden` pushed the
images of the driver `container` there, under its own `v0` tags, and no release here
has a `v0` tag.

The images are built first, but pushed last. Their digests are known without a
push, so the drivers are built with them, and each is tried before anything is
public:

- GitHub's Linux, on x86-64 and on arm64, and its Windows build their own host's
  file, run the driver contract's static checks on it under each name, and make its
  entries by running its `describe`.
- The two Macs' files are built on Linux, which cannot run them: their entries are
  made from what the source states for a Mac (`tools/statement`), and `make test` on
  a Mac holds that to `describe`. They have the ad-hoc signature Go's linker gives,
  and are not notarized.
- On each Linux, podman runs builds with that file and those images, which it pulls
  by digest from a registry on the machine.

Those exact files and images are published: the images, then the files. No build has
been run on an Intel Mac, and the notes say so.

A tag is never moved and a published release never replaced: a fault is fixed
by a new version.

## Before the first tag

An owner of the two packages lets this repository push to them, once. On the
settings page of [holder](https://github.com/orgs/buildwarden/packages/container/holder/settings)
and of [netns](https://github.com/orgs/buildwarden/packages/container/netns/settings),
under "Manage Actions access", add the repository `buildwarden-driver-container`
with the role **Write**. `buildwarden` keeps the access it has.

Without it the release stops at the first push, with nothing published: give the
access, then use **Re-run failed jobs**.

## Before tagging

1. Run the last pull request's dry run again, from the Actions page with **Re-run
   all jobs**. It stops when Alpine has moved a package of the network isolation
   image since: move its pin first ("When Alpine has moved a package"). Alpine can
   still move between this and the tag.
2. Tag that commit, with an annotated tag, and push the tag, alone:

   ```sh
   git tag -a -m <tag> <tag> <commit>
   git push origin <tag>
   ```

## The source

The network isolation image holds Alpine's programs, most of them under the GPL:
iptables, nftables, BusyBox, readline and others. The drivers and the holder hold
Go code alone, under permissive licences. Every release links the source of
everything in the image and offers it for three years, and the offer must hold when
a link no longer does: so the release has the source itself, as
`warden-driver-container-sources.tar`, and nobody keeps another copy.

The workflow makes that file with
[`tools/netns-image/fetch-sources.sh`](../tools/netns-image/fetch-sources.sh), which
downloads what [`tools/netns-image/sources`](../tools/netns-image/sources) pins,
Alpine's recipes and its own copies of the upstream files, and checks each. A file
that cannot be had stops the release, so that none is published with a link that is
already dead.

A request comes as an issue here: answer it with that file of the release. For
those three years, do not delete a release.

## A dry run

Label a pull request `release`: the workflow runs everything but the tag's
check and the publishing, on the pull request's own head, and again at each
push, which cancels the run of the older head. It pushes no image and needs no
access to the packages. Its version is `0.0.0-dryrun`, its entries name an address
that does not exist, and its drivers name images that no registry has, so a build
with one stops as it pulls them. The files are kept for 14 days, as the run's
artifact `release`, and the images as `images`:

```sh
run=$(gh run list -w release.yml -c "$(git rev-parse HEAD)" -L 1 --json databaseId -q '.[0].databaseId')
gh run download "$run" -n release -D release
chmod +x release/warden-driver-container-*
```

## A failed run

Run it again from the Actions page with **Re-run failed jobs**, within 14 days.
The publish job takes the files and images the other jobs left; it goes on past an
image that is pushed already, and replaces a draft that a failed run left. Never
**Re-run all jobs** once an image is pushed: images built again have other digests,
and the release refuses to move their tag. A fault in the code needs a new version:
the one that failed stays unused.

### When Alpine has moved a package

The image's Containerfile pins Alpine's base image by digest, but not what `apk add`
puts on it, and Alpine keeps only a branch's current packages. When one is not the
one that [`tools/netns-image/sources`](../tools/netns-image/sources) pins, the
release stops, showing both, and nothing is published: the source it offers would be
of another program. Set the package's version, commit and files in `sources` and in
`source-offer.txt`; `make test` holds the two together, and `sources` says where each
value is found. That is an ordinary change. Then tag the next version.

A published release is not affected: its image is what it was.
