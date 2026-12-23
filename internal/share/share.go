// Package share exports host directories to a VM through virtiofsd.
package share

import (
	"crypto/sha256"
	"fmt"
	"strings"

	"go.virtualstaticvoid.com/bivvy/internal/config"
)

// Tag names a mount on the virtio bus. It depends only on the guest path, so
// it stays the same when mounts are added or removed.
func Tag(m config.Mount) string {
	return fmt.Sprintf("bivvy-%x", sha256.Sum256([]byte(m.Guest)))[:14]
}

// Args returns the virtiofsd command line. The daemon runs as the invoking
// user in a namespace that contains only the shared directory and that user,
// who is root there. It cannot create files owned by anyone else, so every
// guest user is mapped to that user, whose files in turn belong to the same
// UID in the guest.
func Args(socket string, m config.Mount, uid, gid int) []string {
	const all = 1<<32 - 1
	args := []string{
		"--socket-path", socket,
		"--shared-dir", m.Host,
		"--sandbox", "namespace",
		"--log-level", "warn",
	}
	for _, id := range []struct {
		kind string
		host int
	}{{"uid", uid}, {"gid", gid}} {
		args = append(args,
			"--"+id.kind+"-map", fmt.Sprintf(":0:%d:1:", id.host),
			"--translate-"+id.kind, fmt.Sprintf("squash-guest:0:0:%d", all),
			"--translate-"+id.kind, fmt.Sprintf("host:0:%d:1", id.host),
		)
	}
	if m.ReadOnly {
		args = append(args, "--readonly")
	}
	return args
}

const (
	fstabBegin = "# bivvy begin"
	fstabEnd   = "# bivvy end"
)

// Script returns a root shell script that makes the guest's mounts match
// mounts. It keeps them in /etc/fstab so that they return if the guest reboots.
// Services started at boot may already be using a mount, so those that stay are
// adjusted in place rather than unmounted.
func Script(mounts []config.Mount) string {
	var b strings.Builder
	var keep strings.Builder // guest paths, each surrounded by spaces
	for _, m := range mounts {
		keep.WriteString(" " + m.Guest + " ")
	}
	fmt.Fprintf(&b, `set -e
sed -n '/^%[1]s/,/^%[2]s/p' /etc/fstab | awk '!/^#/ {print $2}' | while read -r dir; do
  case '%[3]s' in *" $dir "*) ;; *) umount "$dir" 2>/dev/null || true ;; esac
done
sed -i '/^%[1]s/,/^%[2]s/d' /etc/fstab
`, fstabBegin, fstabEnd, keep.String())
	if len(mounts) == 0 {
		return b.String()
	}
	fmt.Fprintf(&b, "cat >>/etc/fstab <<'EOF'\n%s\n", fstabBegin)
	for _, m := range mounts {
		opts := "nofail"
		if m.ReadOnly {
			opts = "ro,nofail"
		}
		fmt.Fprintf(&b, "%s %s virtiofs %s 0 0\n", Tag(m), m.Guest, opts)
	}
	fmt.Fprintf(&b, "%s\nEOF\nsystemctl daemon-reload\n", fstabEnd)
	for _, m := range mounts {
		// The path was validated to contain no shell characters.
		mode := "rw"
		if m.ReadOnly {
			mode = "ro"
		}
		fmt.Fprintf(&b, `mkdir -p '%[1]s'
if mountpoint -q '%[1]s'; then mount -o remount,%[2]s '%[1]s'; else mount '%[1]s'; fi
`, m.Guest, mode)
	}
	return b.String()
}
