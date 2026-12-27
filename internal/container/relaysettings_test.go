package container

import (
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/buildwarden/buildwarden/driver/drivercmd"
	"github.com/buildwarden/buildwarden/driver/relaysource"
)

// relayOf is the relay the settings in the project file body and in the
// environment name, read by command through the kit as a build reads them.
func relayOf(t *testing.T, r *runtimeTest, body string) (relayChoice, error) {
	t.Helper()
	r.configure(body)
	set, err := drivercmd.ResolveRelay("container", Settings,
		drivercmd.RelayKeys{Compatible: []string{relayEntry}}, drivercmd.CmdRun, nil,
		r.file, os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	return relaySettings(set)
}

// With nothing set the relay is the pinned release's, by the one entry the
// driver runs, and nothing is checked of it (GLOBAL-12); each of the three
// keys replaces its own default and no other, the driver's table before
// [driver].
func TestRelaySettings(t *testing.T) {
	r := newRuntimeTest(t)
	got, err := relayOf(t, r, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.image != "" || got.source != defaultRelaySource ||
		got.shapes.String() != "[binary:linux/native] by the driver's default" ||
		got.check != (relaysource.Check{}) ||
		got.where() != "the driver's default relay_source" {
		t.Errorf("nothing set: %+v", got)
	}
	got, err = relayOf(t, r, "[driver]\nrelay_source = \"https://other.example/\"\n"+
		"relay_verify = \"manifest\"\n[driver.container]\nrelay_source = \"/srv/relay\"\n"+
		"relay_shapes = [\"binary:linux/native\"]\n")
	if err != nil {
		t.Fatal(err)
	}
	if got.source != "/srv/relay" ||
		got.where() != r.inFile("[driver.container] relay_source") ||
		got.shapes.Where != "in "+r.file || got.check.Kind != relaysource.CheckManifest ||
		got.check.Asked != "relay_verify = manifest in "+r.file {
		t.Errorf("the keys set: %+v", got)
	}
}

// A named image beside any key of a release is refused, naming both places,
// from every place either can be set, by the probe of run and by doctor,
// and so before anything is created; "" and none are values the user wrote
// too.
func TestRelayImageBesideReleaseKeys(t *testing.T) {
	const image = "registry.example/relay:v1"
	keys := map[string][]string{
		"relay_source": {`"https://mirror.example/relay/"`, `""`},
		"relay_shapes": {`["binary:linux/native"]`},
		"relay_verify": {`"manifest"`, `"none"`},
	}
	images := []struct{ table, label string }{
		{"driver.container", "[driver.container] relay_image"},
		{"runtime", "[runtime] relay_image"},
		{"", "WARDEN_RELAY_IMAGE"},
	}
	for key, values := range keys {
		for _, value := range values {
			for _, table := range []string{"driver", "driver.container"} {
				for _, img := range images {
					for _, cmd := range runtimeCommands[:2] {
						name := img.label + " with [" + table + "] " + key + " = " +
							value + ", " + cmd.name
						t.Run(name, func(t *testing.T) {
							r := newRuntimeTest(t)
							body := "[" + table + "]\n" + key + " = " + value + "\n"
							switch img.table {
							case "":
								t.Setenv("WARDEN_RELAY_IMAGE", image)
							case table: // one table, both keys
								body += "relay_image = \"" + image + "\"\n"
							default:
								body += relayImageFile(img.table, image)
							}
							r.configure(body)
							where := img.label
							if img.table != "" {
								where = r.inFile(img.label)
							}
							wantFixable(t, cmd.call(r), where+" and "+
								r.inFile("["+table+"] "+key)+" are both set: a named "+
								"relay image is not taken from a release",
								"remove one of them; to keep "+key+" for other drivers, "+
									"set it under their own [driver.<name>] tables")
						})
					}
				}
			}
		}
	}
}

// relay_image = "dev" is refused in its own words, from each place, now that
// the driver builds no relay from source.
func TestRelayImageDev(t *testing.T) {
	const fix = "remove it to use the released relay, or set relay_source to a relay " +
		"binary you built"
	for _, cmd := range runtimeCommands[:2] {
		for _, table := range []string{"driver.container", "runtime"} {
			r := newRuntimeTest(t)
			r.configure(relayImageFile(table, "dev"))
			wantFixable(t, cmd.call(r), r.inFile("["+table+"] relay_image")+
				" is \"dev\": the driver no longer builds a relay from source", fix)
		}
		r := newRuntimeTest(t)
		t.Setenv("WARDEN_RELAY_IMAGE", "dev")
		wantFixable(t, cmd.call(r), "WARDEN_RELAY_IMAGE is \"dev\": the driver no longer "+
			"builds a relay from source", fix)
	}
}

// The relay's settings are checked with nothing downloaded: a source that
// does not exist passes the probe and doctor, whose errors here are at most
// the runtime's.
func TestRelaySourceNotReadByTheProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake runtime is a POSIX shell script")
	}
	for _, cmd := range runtimeCommands[:2] {
		r := newRuntimeTest(t)
		dockerOnPath(t, dockerAnswers)
		r.configure("[driver]\nrelay_source = \"/no/such/relay\"\n")
		if err := cmd.call(r); err != nil {
			t.Errorf("%s: %v", cmd.name, err)
		}
	}
}

// describe lists the three keys, their defaults in their help, and the one
// entry the driver runs (DRV-71, DRV-72).
func TestDescribeRelay(t *testing.T) {
	d, err := Driver().Description()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(d.Capabilities.RelayShapes, " "); got != "binary:linux/native" {
		t.Errorf("relay_shapes %q", got)
	}
	usage := map[string]string{}
	for _, k := range d.Keys {
		usage[k.Key] = k.Usage
	}
	for key, def := range map[string]string{"driver.relay_source": defaultRelaySource,
		"driver.relay_shapes": `["binary:linux/native"]`,
		"driver.relay_verify": "none (default)"} {
		if !strings.Contains(usage[key], def) {
			t.Errorf("%s's help %q does not state its default %q", key, usage[key], def)
		}
	}
}
