package vm

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"go.virtualstaticvoid.com/bivvy/internal/config"
	"go.virtualstaticvoid.com/bivvy/internal/disk"
	"go.virtualstaticvoid.com/bivvy/internal/hypervisor"
	"go.virtualstaticvoid.com/bivvy/internal/image"
	"go.virtualstaticvoid.com/bivvy/internal/network"
	"go.virtualstaticvoid.com/bivvy/internal/paths"
	"go.virtualstaticvoid.com/bivvy/internal/seed"
	"go.virtualstaticvoid.com/bivvy/internal/share"
	"go.virtualstaticvoid.com/bivvy/internal/sshx"
	"go.virtualstaticvoid.com/bivvy/internal/tools"
)

const (
	DefaultStopTimeout = 60 * time.Second
	readyTimeout       = 5 * time.Minute
	cloudInitTimeout   = 20 * time.Minute // it may install packages
	// SuperviseCommand is the hidden command that runs Supervise. It finds the
	// file to report to at descriptor ReportFD.
	SuperviseCommand = "__supervise"
	ReportFD         = 3
)

func Create(ctx context.Context, d Definition, log io.Writer) (*VM, error) {
	if err := paths.Check(); err != nil {
		return nil, err
	}
	unlock, err := lock(d.ID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if _, err := Load(d.ID); !errors.Is(err, ErrNotFound) {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%s already exists", d.ID)
	}

	var extra []byte
	var extraDigest string
	if d.Spec.CloudInit != "" {
		if extra, err = os.ReadFile(d.Spec.CloudInit); err != nil {
			return nil, err
		}
		extraDigest = digest(extra)
	}
	img, err := image.Get(ctx, d.Spec.Image, log)
	if err != nil {
		return nil, err
	}
	if d.Spec.Disk < img.Size {
		return nil, fmt.Errorf("%s: the disk must be at least %d MiB to hold %s", d.ID, (img.Size+1<<20-1)>>20, d.Spec.Image)
	}
	fmt.Fprintf(log, "Creating %s from %s\n", d.ID, d.Spec.Image)

	v := &VM{
		ID: d.ID, Name: d.Name, Project: d.Project, Spec: d.Spec, Image: img,
		SeedDigest: extraDigest, Created: time.Now(),
	}
	if err := v.checkSocketPath(); err != nil {
		return nil, err
	}
	if v.MAC, err = newMAC(); err != nil {
		return nil, err
	}
	unlockPorts, err := lockPorts()
	if err != nil {
		return nil, err
	}
	defer unlockPorts()
	if v.SSHPort, err = v.pickSSHPort(); err != nil {
		return nil, err
	}

	// Build the VM out of sight and move it into place when it is complete.
	if err := os.MkdirAll(paths.VMs(), 0o700); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(paths.VMs(), ".new-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp) // no effect once renamed
	if err := v.populate(tmp, extra); err != nil {
		return nil, err
	}
	return v, os.Rename(tmp, dir(v.ID))
}

func (v *VM) populate(dir string, extraUserData []byte) error {
	userKey, userPub, err := sshx.NewKey("bivvy")
	if err != nil {
		return err
	}
	hostKey, hostPub, err := sshx.NewKey("bivvy")
	if err != nil {
		return err
	}
	for name, text := range map[string]string{
		"id_ed25519":     userKey,
		"id_ed25519.pub": userPub + "\n",
		"known_hosts":    v.SSH().KnownHostsLine(hostPub),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			return err
		}
	}
	if err := seed.Write(filepath.Join(dir, "seed.iso"), seed.Options{
		InstanceID: fmt.Sprintf("%s-%d", v.ID, v.Created.Unix()), Hostname: v.Name,
		User: v.Spec.User, UID: os.Getuid(), AuthorizedKey: userPub,
		HostPrivateKey: hostKey, HostPublicKey: hostPub, UserData: extraUserData,
	}); err != nil {
		return err
	}
	if err := disk.CreateOverlay(filepath.Join(dir, "disk.qcow2"), v.Image.Path(), v.Image.Format, v.Spec.Disk); err != nil {
		return err
	}
	return v.saveIn(dir)
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func newMAC() (string, error) {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[0] = b[0]&^1 | 2 // unicast, locally administered
	return net.HardwareAddr(b).String(), nil
}

func (v *VM) pickSSHPort() (int, error) {
	all, err := List()
	if err != nil {
		return 0, err
	}
	taken := map[int]bool{}
	for _, other := range all {
		if other.ID != v.ID {
			taken[other.SSHPort] = true
		}
	}
	return network.PickSSHPort(v.Spec.Address, taken)
}

func (v *VM) changeSSHPort() error {
	unlock, err := lockPorts()
	if err != nil {
		return err
	}
	defer unlock()
	if v.SSHPort, err = v.pickSSHPort(); err != nil {
		return err
	}
	return v.save()
}

// apply takes over the settings that may change between boots, and warns about
// changes to those that may not.
func (v *VM) apply(s config.Spec, log io.Writer) {
	fixed := func(name string, changed bool) {
		if changed {
			fmt.Fprintf(log, "Warning: %s: the new %s only takes effect after \"bivvy destroy\" and \"bivvy up\"\n", v.ID, name)
		}
	}
	fixed("image", s.Image != v.Spec.Image)
	fixed("disk size", s.Disk != v.Spec.Disk)
	fixed("user", s.User != v.Spec.User)
	var now string
	if s.CloudInit != "" {
		if b, err := os.ReadFile(s.CloudInit); err == nil {
			now = digest(b)
		}
	}
	fixed("cloud_init", now != v.SeedDigest)

	v.Spec.CPUs, v.Spec.Memory, v.Spec.Address = s.CPUs, s.Memory, s.Address
	v.Spec.Domains, v.Spec.UnmanagedHosts = s.Domains, s.UnmanagedHosts
	v.Spec.Ports, v.Spec.Mounts, v.Spec.Provision = s.Ports, s.Mounts, s.Provision
}

// Start boots the VM, first updating it to spec if that is not nil. It returns
// as soon as the guest is booting, and reports whether it was started by this
// call.
func Start(ctx context.Context, id string, spec *config.Spec, log io.Writer) (*VM, bool, error) {
	unlock, err := lock(id)
	if err != nil {
		return nil, false, err
	}
	defer unlock()
	v, err := Load(id)
	if err != nil {
		return nil, false, err
	}
	if v.Running() {
		return v, false, nil
	}
	if spec != nil {
		v.apply(*spec, log)
	}
	if err := v.prepare(ctx, log); err != nil {
		return nil, false, fmt.Errorf("%s: %w", id, err)
	}
	if err := v.save(); err != nil {
		return nil, false, err
	}
	fmt.Fprintf(log, "Starting %s\n", id)
	if err := v.launch(); err != nil {
		return nil, false, fmt.Errorf("%s: %w", id, err)
	}
	return v, true, nil
}

// prepare checks everything a launch needs, to fail early with a clear message.
func (v *VM) prepare(ctx context.Context, log io.Writer) error {
	if err := tools.CheckKVM(); err != nil {
		return err
	}
	passt, err := tools.Passt.Find()
	if err != nil {
		return err
	}
	if err := tools.CheckPasst(passt); err != nil {
		return err
	}
	if len(v.Spec.Mounts) > 0 {
		if _, err := tools.Virtiofsd.Find(); err != nil {
			return err
		}
	}
	if _, err := os.Stat(v.Image.Path()); err != nil {
		return fmt.Errorf("the image this VM was created from is gone: %w", err)
	}
	for _, m := range v.Spec.Mounts {
		if _, err := os.Stat(m.Host); err != nil {
			return err
		}
	}
	if err := v.reap(); err != nil {
		return err
	}
	if v.Published, err = network.Publish(v.Spec.Ports, network.FirstUserPort()); err != nil {
		return err
	}
	hint := false
	for i, p := range v.Published {
		asked := v.Spec.Ports[i]
		if err := network.CheckFree(p); err != nil {
			if p != asked {
				return fmt.Errorf("port %d needs root, and its replacement cannot be used: %w", asked.Host, err)
			}
			return err
		}
		if p != asked {
			fmt.Fprintf(log, "Publishing port %d as %d, because ports below %d need root\n", asked.Host, p.Host, network.FirstUserPort())
			// The command that doctor shows allows ports from 80 up.
			hint = hint || asked.Host >= 80
		}
	}
	if hint {
		fmt.Fprintln(log, "Run \"bivvy doctor\" to see how to allow them")
	}
	if network.CheckFree(config.Port{Bind: v.Spec.Address, Host: v.SSHPort, Proto: "tcp"}) != nil {
		if err := v.changeSSHPort(); err != nil {
			return err
		}
	}
	vmm, firmware, err := tools.Downloads()
	if err != nil {
		return err
	}
	for _, d := range []tools.Download{vmm, firmware} {
		if _, err := d.Ensure(ctx, log); err != nil {
			return err
		}
	}
	return nil
}

func (v *VM) launch() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	out, err := os.Create(v.file("supervisor.log"))
	if err != nil {
		return err
	}
	defer out.Close()
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()

	cmd := exec.Command(self, SuperviseCommand, v.ID)
	cmd.Dir = "/"
	cmd.Stdout, cmd.Stderr = out, out
	cmd.ExtraFiles = []*os.File{w} // becomes ReportFD
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Start()
	w.Close()
	if err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }() // its report says what matters

	msg, err := io.ReadAll(r) // ends when the supervisor closes its end or dies
	if err != nil {
		return err
	}
	switch string(msg) {
	case readyMessage:
		return nil
	case "":
		return fmt.Errorf("the supervisor died; see %s", out.Name())
	default:
		return errors.New(string(msg))
	}
}

func (v *VM) WaitReady(ctx context.Context, log io.Writer) error {
	fmt.Fprintf(log, "Waiting for %s to boot\n", v.ID)
	wait, cancel := context.WithTimeout(ctx, readyTimeout)
	defer cancel()
	err := v.SSH().Wait(wait, func() error {
		if !v.Running() {
			return errors.New("the VM stopped while booting")
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("%s: %w; see \"bivvy logs\"", v.ID, err)
	}
	// Exit status 2 means that cloud-init finished with minor complaints.
	const waitForCloudInit = `command -v cloud-init >/dev/null || exit 0
cloud-init status --wait >/dev/null 2>&1; rc=$?
[ $rc -ne 1 ] || cloud-init status --long`
	setup, cancel := context.WithTimeout(ctx, cloudInitTimeout)
	defer cancel()
	if err := v.SSH().Run(setup, waitForCloudInit, nil, log, log); err != nil {
		return fmt.Errorf("%s: waiting for cloud-init: %w", v.ID, err)
	}
	if err := v.runRoot(ctx, share.Script(v.Spec.Mounts), log); err != nil {
		return fmt.Errorf("%s: set up mounts: %w", v.ID, err)
	}
	return nil
}

// Stop reports whether the VM was running.
func Stop(ctx context.Context, id string, force bool, timeout time.Duration, log io.Writer) (bool, error) {
	unlock, err := lock(id)
	if err != nil {
		return false, err
	}
	defer unlock()
	v, err := Load(id)
	if err != nil {
		return false, err
	}
	return v.stop(ctx, force, timeout, log)
}

func (v *VM) stop(ctx context.Context, force bool, timeout time.Duration, log io.Writer) (bool, error) {
	if !v.Running() {
		return false, v.reap()
	}
	client := hypervisor.NewClient(v.socket("api"))
	if !force {
		fmt.Fprintf(log, "Stopping %s\n", v.ID)
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			// Repeat the request: a guest that is still booting ignores it.
			_ = client.PowerButton(ctx) // fails while the VM is going away
			if v.waitStopped(ctx, min(5*time.Second, time.Until(deadline))) {
				return true, nil
			}
			if err := ctx.Err(); err != nil {
				return true, err
			}
		}
		fmt.Fprintf(log, "%s did not shut down within %s; cutting it off\n", v.ID, timeout)
	}
	_ = client.Shutdown(ctx) // whatever this leaves behind is killed below
	v.waitStopped(ctx, 5*time.Second)
	if err := v.reap(); err != nil {
		return true, err
	}
	if !v.waitStopped(ctx, 5*time.Second) {
		return true, fmt.Errorf("%s is still running", v.ID)
	}
	return true, nil
}

func (v *VM) waitStopped(ctx context.Context, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for v.Running() {
		if ctx.Err() != nil || time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
	return true
}

func Destroy(ctx context.Context, id string, log io.Writer) error {
	unlock, err := lock(id)
	if err != nil {
		return err
	}
	defer unlock()
	v, err := Load(id)
	if err != nil {
		return err
	}
	if _, err := v.stop(ctx, true, 0, log); err != nil {
		return err
	}
	fmt.Fprintf(log, "Destroying %s\n", id)
	return os.RemoveAll(dir(id))
}

func (v *VM) UsesImage(img image.Image) bool { return v.Image.Digest == img.Digest }
