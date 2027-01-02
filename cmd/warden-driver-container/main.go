// Command warden-driver-container is three container drivers
// (specs/driver-contract/v1.md) in one program: warden runs it as
// warden-driver-finch, warden-driver-podman or warden-driver-docker, and it builds
// in the container runtime its file is named for.
package main

import (
	"github.com/buildwarden/buildwarden-driver-container/internal/container"
	"github.com/buildwarden/buildwarden/driver/drivercmd"
)

func main() { drivercmd.MainOf(container.Names, container.Driver) }
