# The container driver's build. Unless VERSION and the two images are given, as a
# release does, it is a dev build, which makes its helper images from this tree
# when a build starts (docs/guide.md, "Building from source").

GOLANGCI_LINT ?= golangci-lint
# EXE is ".exe" when the target OS is Windows, where warden finds a driver only
# by its .exe name; go env GOEXE follows GOOS, so a cross-build gets none.
EXE := $(shell go env GOEXE)

# The drivers one file is, each named for its container runtime.
RUNTIMES := finch podman docker
# RUNTIME is the one that driver-conformance and build-link run. There is no
# default: they stop when it is not set (runtime-named).
RUNTIME ?=

.PHONY: build assets clean-assets test-assets warden driver-conformance build-link runtime-named test lint tidy clean

# The driver's guest file, where it embeds it from; it is not tracked.
GUESTFILES := internal/container/guestfiles

# dist/warden-driver-finch, -podman and -docker: the drivers, for the host, the
# same bytes under three names with the guest file inside. An earlier build's
# dist/warden-driver-container goes: warden would find it, and it is no driver
# now. The copies are new files, never written over old ones: macOS kills a
# program whose signed file changed in place. Without cgo, so that a Linux file
# needs no C library, and with -trimpath, so that none has the builder's paths.
#
# A release gives VERSION, the driver's version, with HOLDER_IMAGE and
# NETNS_IMAGE, the two helper images it publishes, by digest
# (docs/releasing.md): all three or none, as a driver that names a version has no
# source tree to make its images from. GOOS and GOARCH in the environment build
# for another platform.
VERSION ?=
HOLDER_IMAGE ?=
NETNS_IMAGE ?=
CONTAINER := github.com/buildwarden/buildwarden-driver-container/internal/container
RELEASE := $(words $(VERSION) $(HOLDER_IMAGE) $(NETNS_IMAGE))
RELEASE_FLAGS := $(if $(filter 3,$(RELEASE)),-ldflags "-X $(CONTAINER).Version=$(VERSION) \
	-X $(CONTAINER).holderImageRef=$(HOLDER_IMAGE) \
	-X $(CONTAINER).netnsImageRef=$(NETNS_IMAGE)")
build: assets
	$(if $(filter 0 3,$(RELEASE)),,$(error give VERSION, HOLDER_IMAGE and NETNS_IMAGE together, or none))
	mkdir -p dist
	rm -f dist/warden-driver-container$(EXE) $(RUNTIMES:%=dist/warden-driver-%$(EXE))
	CGO_ENABLED=0 go build -tags guestfiles -trimpath $(RELEASE_FLAGS) \
		-o dist/warden-driver-finch$(EXE) ./cmd/warden-driver-container
	cp dist/warden-driver-finch$(EXE) dist/warden-driver-podman$(EXE)
	cp dist/warden-driver-finch$(EXE) dist/warden-driver-docker$(EXE)

# The guest file: warden-io for Linux and the architecture the driver is built
# for, from the kit's pin. The old one goes first, so that none outlives a
# make that failed and the driver's build then stops on it.
assets: clean-assets
	GOOS=linux CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" \
		-o $(GUESTFILES)/warden-io-linux github.com/buildwarden/buildwarden/cmd/warden-io

clean-assets:
	rm -f $(GUESTFILES)/warden-io-linux

# What the driver embeds, checked in a test build that embeds it, after make
# assets or make build. make test needs no guest file.
test-assets:
	go test -tags guestfiles ./$(GUESTFILES)

# dist/warden: warden at the kit's pin, without cgo, to run the driver
# beside. It is not this repository's product, so build does not make it.
warden:
	CGO_ENABLED=0 go build -o dist/warden$(EXE) github.com/buildwarden/buildwarden/cmd/warden

# The driver contract's conformance suite at the kit's pin, against the
# driver of RUNTIME in dist, or the file DRIVER names, its exit code passed on. The lifecycle tier runs real
# builds, so it needs a host the driver runs on; DRIVER_CONFORMANCE_FLAGS are
# driver-conformance's flags for that host (--driver-arg, --config-file,
# --base-image, --skip, --smoke, ...). With none it is the qualification
# tier: every case for every guest OS the driver lists.
DRIVER ?=
driver-conformance: $(if $(DRIVER),,runtime-named)
	go build -o dist/driver-conformance$(EXE) \
		github.com/buildwarden/buildwarden/conformance/driver/cmd/driver-conformance
	dist/driver-conformance$(EXE) --driver $(or $(DRIVER),dist/warden-driver-$(RUNTIME)$(EXE)) $(DRIVER_CONFORMANCE_FLAGS)

# The build link's native cases (DRV-83; docs/guide.md, "The build link"):
# real builds with the driver of RUNTIME. Evidence goes to BUILD_LINK_OUT,
# by default dist/build-link/<UTC time>. It needs no driver on PATH. A case
# not run passes only when the platform cannot run it by its nature (finch's
# 4-engine, the shell cases on Windows) or BUILD_LINK_ALLOW_SKIP names it, as
# CI's job does; any other fails. make exits 0 when no case fails, and 2 on
# any failure; the program is built and run rather than go run, which turns
# every failure into 1, so make's "Error <code>" line names its code: 1 when
# a case failed, 2 when it could not start.
#
# BUILD_LINK_IMAGES is where the builds' base images come from. Each build pulls
# its image again, and Docker Hub allows an address 100 anonymous pulls an hour,
# which a round of native cases uses up, so by default it is Amazon's copy of the
# official images. CI names Docker Hub: Amazon caps an address's data, and
# GitHub's runners share theirs with other projects.
BUILD_LINK_OUT ?=
BUILD_LINK_IMAGES ?= public.ecr.aws/docker/library
build-link: runtime-named build warden
	go build -o dist/build-link-cases$(EXE) ./tools/build-link
	dist/build-link-cases$(EXE) -runtime "$(RUNTIME)" -out "$(BUILD_LINK_OUT)" \
		-images "$(BUILD_LINK_IMAGES)"

runtime-named:
	$(if $(filter $(RUNTIMES),$(RUNTIME)),@:,$(error set RUNTIME to one of: $(RUNTIMES)))

test:
	go test ./...

lint:
	@test -z "$$(gofmt -l .)" || { echo "gofmt: not formatted:"; gofmt -l .; exit 1; }
	go vet ./...
	$(GOLANGCI_LINT) run

tidy:
	go mod tidy

clean: clean-assets
	rm -rf dist
