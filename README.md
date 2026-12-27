# buildwarden-driver-container

The BuildWarden container driver: one driver, as its own binary that speaks the driver contract (seam 9), built on the kit.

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

`warden` runs the container driver by default, finding
`warden-driver-container` on `PATH`, then beside itself. To build and run it
from this repository, with Go and a container runtime (finch, podman or
docker):

```sh
make build    # dist/warden-driver-container, with warden-io embedded
make warden   # dist/warden, at the BuildWarden version go.mod pins
dist/warden driver list   # container: dist/warden-driver-container, beside warden
dist/warden build --guest container:linux --dockerfile Dockerfile
```

`make test` runs the tests, the driver contract's static tier among them;
`make lint` the linters; `make driver-conformance` the contract's suite
against the driver. [The guide](docs/guide.md) has the runtime, its
settings, the messages and building from source; [How it
works](docs/how-it-works.md) the driver's flow. Report a defect at
[the issues](https://github.com/buildwarden/buildwarden-driver-container/issues/new).

## License

Apache License 2.0; see [LICENSE](LICENSE).
