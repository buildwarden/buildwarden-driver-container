package container

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/buildwarden/buildwarden/driver"
	"github.com/buildwarden/buildwarden/driver/drivercmd"
)

const relayImageFix = "set it to an image reference such as " +
	"registry.example/relay:v1, or remove it"

// Empty and references pass (dev is TestRelayImageDev's); a value shaped like an option, or holding
// a space or a control character, is refused from the file and
// from WARDEN_RELAY_IMAGE, by the probe of run and by doctor, before the runtime is
// looked for: each driver reads its own table.
func TestRelayImageShape(t *testing.T) {
	passes := []string{"", "ghcr.io/buildwarden/relay:v0.2.0",
		"localhost:5000/relay@sha256:0123", "relay"}
	refused := map[string]string{
		"an option":                 "--volume=/:/host",
		"a short option":            "-v",
		"a space":                   "relay --privileged",
		"a tab":                     "relay\t--privileged",
		"a line break":              "relay\nx",
		"an escape character":       "relay\x1b[2J",
		"a right-to-left override":  "a\u202eb",
		"a zero-width space":        "a\u200bb",
		"a leading byte order mark": "\ufeff--x",
		"a no-break space":          "relay\u00a0x",
	}
	// What a refusal of the runtime looks like: no runtime answers in the
	// test, which is not this test's subject.
	isRuntimeError := func(err error) bool {
		return err != nil && !strings.Contains(err.Error(), "relay_image") &&
			!strings.Contains(err.Error(), "WARDEN_RELAY_IMAGE")
	}
	commands := map[string]func(r *runtimeTest) error{
		"the probe of run": runtimeCommands[0].call,
		"doctor":           runtimeCommands[1].call,
	}
	for _, driver := range Names {
		for _, v := range passes {
			t.Run(driver+" passes "+v, func(t *testing.T) {
				r := newRuntimeTest(t, driver)
				t.Setenv("PATH", t.TempDir()) // no runtime, on any host
				r.configure(relayImageFile(driver, v))
				err := runtimeCommands[0].call(r)
				if err != nil && !isRuntimeError(err) {
					t.Errorf("probe: %v", err)
				}
			})
		}
	}
	for name, v := range refused {
		for cmd, call := range commands {
			for _, driver := range Names {
				t.Run(cmd+" of "+driver+" refuses "+name, func(t *testing.T) {
					r := newRuntimeTest(t, driver)
					r.configure(relayImageFile(driver, v))
					msg := r.inFile("[driver."+driver+"] relay_image") + " is " +
						strconv.Quote(v) + ": not an image reference"
					wantFixable(t, call(r), msg, relayImageFix)
				})
			}
			t.Run(cmd+" refuses "+name+" from WARDEN_RELAY_IMAGE", func(t *testing.T) {
				r := newRuntimeTest(t, "podman")
				r.configure(relayImageFile("podman", "dev"))
				t.Setenv("WARDEN_RELAY_IMAGE", v)
				wantFixable(t, call(r), "WARDEN_RELAY_IMAGE is "+strconv.Quote(v)+
					": not an image reference", relayImageFix)
			})
		}
	}
}

// WARDEN_IMAGE, the variable's earlier name, is the build's image: the driver
// does not take it for the relay's, whatever it holds.
func TestWardenImageIsNotTheRelays(t *testing.T) {
	r := newRuntimeTest(t, "podman")
	t.Setenv("WARDEN_IMAGE", "--help")
	set := r.settings(drivercmd.CmdRun)
	if v, ok := set.String("relay-image"); ok {
		t.Errorf("relay-image = %q, from %s", v, set.Source("relay-image"))
	}
}

func relayImageFile(name, v string) string {
	return "[driver." + name + "]\nrelay_image = " + tomlString(v) + "\n"
}

// wantFixable checks that err is a FixableError with msg and fix.
func wantFixable(t *testing.T, err error, msg, fix string) {
	t.Helper()
	var fe *driver.FixableError
	if !errors.As(err, &fe) {
		t.Fatalf("got %v, want a FixableError saying %q", err, msg)
	}
	if fe.Msg != msg || fe.Fix != fix {
		t.Errorf("got  %q\n     %q\nwant %q\n     %q", fe.Msg, fe.Fix, msg, fix)
	}
}
