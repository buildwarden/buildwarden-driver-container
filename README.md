# buildwarden-driver-container

The BuildWarden container drivers, `finch`, `podman` and `docker`: one program, named for the container runtime it runs, that speaks the driver contract (seam 9), built on the kit.

This repository is one component of BuildWarden's componentization program,
which splits the project into components that meet only at written seams. The
umbrella design says where the program ends, which component holds what, and
the order of the phases:

- [Componentization](https://github.com/buildwarden/buildwarden/blob/main/docs/design/componentization.md)
- [Program north star](https://github.com/buildwarden/buildwarden/blob/main/docs/design/program-north-star.md)
- The seam specifications and their conformance suites:
  [`buildwarden/buildwarden-specs`](https://github.com/buildwarden/buildwarden-specs)

Work lands on the program trunk, `program/componentization`, by merged pull
requests only, and reaches `main` in the program's landing merge.

## Using it

A file of the program is the driver it is named for: `warden-driver-finch`,
`warden-driver-podman` or `warden-driver-docker`. For a build in a Linux container,
`warden` later than v0.7.0-dev.10 runs the first of the three whose file and runtime
it finds, and downloads a driver when it finds none; `warden driver install podman`
installs one at any time, and with v0.7.0-dev.10 must also be told the registry
([Installing a driver](docs/guide.md#installing-a-driver)). To build and run them
from this repository, with Go and a container runtime (finch, podman or docker):

```sh
make build    # dist/warden-driver-finch, -podman and -docker, with warden-io embedded
make warden   # dist/warden, at the BuildWarden version go.mod pins
dist/warden driver list   # finch, podman and docker, beside warden
dist/warden build --guest container:linux --dockerfile Dockerfile
dist/warden build --driver podman --dockerfile Dockerfile
```

`make test` runs the tests, the driver contract's static tier among them;
`make lint` the linters; `make driver-conformance RUNTIME=podman` the
contract's suite against a driver. [The guide](docs/guide.md) has the runtimes, the
settings, the messages and building from source; [How it
works](docs/how-it-works.md) the driver's flow. Report a defect at
[the issues](https://github.com/buildwarden/buildwarden-driver-container/issues/new).

## License

Apache License 2.0; see [LICENSE](LICENSE).
