//go:build guestfiles

package guestfiles

import (
	"bytes"
	"debug/buildinfo"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

const kitModule = "github.com/buildwarden/buildwarden"

// What make assets made is what a build container needs: warden-io built from
// the kit pin, for Linux and this driver's architecture, without cgo, as the
// base image may have no C library. CI runs it after make build.
func TestEmbedded(t *testing.T) {
	data, err := WardenIO()
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Version}}", kitModule).Output()
	if err != nil {
		t.Fatalf("reading the kit pin: %v", err)
	}
	pin := strings.TrimSpace(string(out))
	info, err := buildinfo.Read(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	set := map[string]string{}
	for _, s := range info.Settings {
		set[s.Key] = s.Value
	}
	if info.Path != kitModule+"/cmd/warden-io" || info.Main.Version != pin ||
		set["GOOS"] != "linux" || set["GOARCH"] != runtime.GOARCH ||
		set["CGO_ENABLED"] != "0" {
		t.Errorf("warden-io is %s %s for %s/%s, CGO_ENABLED=%s; want the pin %s for "+
			"linux/%s, CGO_ENABLED=0", info.Path, info.Main.Version, set["GOOS"],
			set["GOARCH"], set["CGO_ENABLED"], pin, runtime.GOARCH)
	}
}
