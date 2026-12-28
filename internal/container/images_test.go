package container

import (
	"errors"
	"testing"
)

// A released driver's helper images are named by digest, and are pulled only
// when the runtime has none by that very name. The answers are finch 1.19.0's
// own (nerdctl 2.2.2): it finds no image by <name>@<digest>, and lists by the
// digest alone every name the image has. An image that is there from another
// repository only is not the one named. docker and podman answer for the name,
// and are asked once.
func TestSupportImageByDigest(t *testing.T) {
	const (
		digest = "sha256:c0abf7ad061cc7f010650ac3dd39f0abc1e075b595ed6086f5e1f5de294245d3"
		ref    = "ghcr.io/buildwarden/holder@" + digest
		other  = "localhost/other-holder@" + digest
		byName = "image inspect " + ref + "\n"
		again  = "image inspect --format {{json .RepoDigests}} " + digest + "\n"
		pull   = "pull " + ref + "\n"
		noSuch = `echo 'level=fatal msg="1 errors:\nno such image"' >&2; exit 1`
	)
	for _, tc := range []struct{ name, runtime, byDigest, calls string }{
		{"finch has it", "finch", `echo '["` + ref + `"]'`, byName + again},
		{"finch has it under two names", "finch", `echo '["` + other + `","` + ref + `"]'`,
			byName + again},
		{"finch has it from another repository", "finch", `echo '["` + other + `"]'`,
			byName + again + pull},
		{"finch has none", "finch", noSuch, byName + again + pull},
		{"docker has none", "docker", noSuch, byName + pull},
		{"podman has none", "podman", noSuch, byName + pull},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, log := fakeCLI(t, `"image inspect") if [ "$3" = --format ]; then `+
				tc.byDigest+`; else `+noSuch+`; fi ;;`)
			b := &build{d: &runner{runtime: tc.runtime}}
			got, err := b.supportImage(ref, func() (string, error) {
				return "", errors.New("an image was built in the place of the one named")
			})
			if got != ref || err != nil {
				t.Errorf("got %q, %v", got, err)
			}
			if calls := callsOf(log); calls != tc.calls {
				t.Errorf("asked:\n%swant:\n%s", calls, tc.calls)
			}
		})
	}
}
