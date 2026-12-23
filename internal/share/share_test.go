package share

import (
	"strings"
	"testing"

	"go.virtualstaticvoid.com/bivvy/internal/config"
)

func TestScript(t *testing.T) {
	ro := config.Mount{Host: "/h", Guest: "/data", ReadOnly: true}
	s := Script([]config.Mount{ro})
	for _, want := range []string{Tag(ro) + " /data virtiofs ro,nofail 0 0", "mount '/data'", "remount,ro '/data'", "case ' /data ' in"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
	if s := Script(nil); strings.Contains(s, "cat >>") {
		t.Errorf("adds a block for no mounts:\n%s", s)
	}
	if len(Tag(ro)) > 36 {
		t.Error("tag is longer than virtiofs allows")
	}
	if !strings.Contains(strings.Join(Args("/s", ro, 1, 1), " "), "--readonly") {
		t.Error("a read-only mount is writable by the guest")
	}
}
