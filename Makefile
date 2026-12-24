# The container driver's build. No target sets a version: every build is dev,
# so a dev driver builds its executor and holder from this tree, the executor
# the kit's at the version go.mod pins (docs/guide.md, "Building from source").

GOLANGCI_LINT ?= golangci-lint
# EXE is ".exe" when the target OS is Windows, where warden finds a driver only
# by its .exe name; go env GOEXE follows GOOS, so a cross-build gets none.
EXE := $(shell go env GOEXE)

.PHONY: build warden driver-conformance build-link test lint tidy clean

# dist/warden-driver-container: the driver, for the host.
build:
	go build -o dist/warden-driver-container$(EXE) ./cmd/warden-driver-container

# dist/warden: warden at the kit's pin, without cgo, to run the driver
# beside. It is not this repository's product, so build does not make it.
warden:
	CGO_ENABLED=0 go build -o dist/warden$(EXE) github.com/buildwarden/buildwarden/cmd/warden

# The driver contract's conformance suite at the kit's pin, against the
# driver binary DRIVER, its exit code passed on. The lifecycle tier runs real
# builds, so it needs a host the driver runs on; DRIVER_CONFORMANCE_FLAGS are
# driver-conformance's flags for that host (--driver-arg, --config-file,
# --base-image, --skip, --smoke, ...). With none it is the qualification
# tier: every case for every guest OS the driver lists.
DRIVER ?= dist/warden-driver-container$(EXE)
driver-conformance:
	go build -o dist/driver-conformance$(EXE) \
		github.com/buildwarden/buildwarden/conformance/driver/cmd/driver-conformance
	dist/driver-conformance$(EXE) --driver $(DRIVER) $(DRIVER_CONFORMANCE_FLAGS)

# The build link's native cases (DRV-83; docs/guide.md, "The build link"):
# real builds with the host's runtime, RUNTIME when set (finch, podman or
# docker), else the one warden doctor names. Evidence goes to BUILD_LINK_OUT,
# by default dist/build-link/<UTC time>. It needs no driver on PATH. A case
# not run passes only when the platform cannot run it by its nature (finch's
# 4-engine, the shell cases on Windows) or BUILD_LINK_ALLOW_SKIP names it, as
# CI's job does; any other fails. make exits 0 when no case fails, and 2 on
# any failure; the program is built and run rather than go run, which turns
# every failure into 1, so make's "Error <code>" line names its code: 1 when
# a case failed, 2 when it could not start.
RUNTIME ?=
BUILD_LINK_OUT ?=
build-link: build warden
	go build -o dist/build-link-cases$(EXE) ./tools/build-link
	dist/build-link-cases$(EXE) -runtime "$(RUNTIME)" -out "$(BUILD_LINK_OUT)"

test:
	go test ./...

lint:
	@test -z "$$(gofmt -l .)" || { echo "gofmt: not formatted:"; gofmt -l .; exit 1; }
	go vet ./...
	$(GOLANGCI_LINT) run

tidy:
	go mod tidy

clean:
	rm -rf dist
