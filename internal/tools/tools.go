// Package tools finds the programs bivvy drives. The VMM and firmware are
// pinned downloads that the user can override; the rest come from the host's packages.
package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"

	"go.virtualstaticvoid.com/bivvy/internal/paths"
)

// Download is a release file pinned by digest.
type Download struct {
	Name, Version, URL, SHA256 string
	Mode                       os.FileMode
	Custom                     bool // set by the user rather than by bivvy
}

func (d Download) Path() string {
	return filepath.Join(paths.Tools(), d.Name+"-"+d.Version)
}

func (d Download) Ensure(ctx context.Context, log io.Writer) (string, error) {
	if f, err := os.Open(d.Path()); err == nil {
		h := sha256.New()
		_, err = io.Copy(h, f)
		f.Close()
		if err == nil && hex.EncodeToString(h.Sum(nil)) == d.SHA256 {
			return d.Path(), nil
		}
	}
	fmt.Fprintf(log, "Downloading %s %s\n", d.Name, d.Version)
	if err := d.fetch(ctx); err != nil {
		return "", fmt.Errorf("download %s: %w", d.Name, err)
	}
	return d.Path(), nil
}

func (d Download) fetch(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.URL, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", d.URL, resp.Status)
	}
	if err := os.MkdirAll(paths.Tools(), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(paths.Tools(), d.Name+".*.part")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no effect once renamed
	defer tmp.Close()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), resp.Body); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != d.SHA256 {
		return fmt.Errorf("checksum mismatch for %s: got %s, want %s", d.URL, got, d.SHA256)
	}
	if err := tmp.Chmod(d.Mode); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), d.Path())
}

// Host is a program that must be installed on the host.
type Host struct {
	Name    string
	Package string
	dirs    []string // searched as well as $PATH
}

var (
	Passt     = Host{Name: "passt", Package: "passt"}
	Virtiofsd = Host{Name: "virtiofsd", Package: "virtiofsd", dirs: []string{"/usr/libexec", "/usr/lib", "/usr/lib/qemu"}}
	SSH       = Host{Name: "ssh", Package: "openssh-client"}
	SCP       = Host{Name: "scp", Package: "openssh-client"}
)

func (h Host) Find() (string, error) {
	if p, err := exec.LookPath(h.Name); err == nil {
		return filepath.Abs(p)
	}
	for _, dir := range h.dirs {
		if p, err := exec.LookPath(filepath.Join(dir, h.Name)); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s is not installed: install the %q package with your package manager (e.g. sudo apt install %s)", h.Name, h.Package, h.Package)
}

// CheckPasst reports whether passt is new enough to drive cloud-hypervisor.
func CheckPasst(path string) error {
	out, err := exec.Command(path, "--help").CombinedOutput()
	if len(out) == 0 && err != nil {
		return err
	}
	if !bytes.Contains(out, []byte("--vhost-user")) {
		return errors.New("passt is too old: it does not support --vhost-user (2024-11 or later is needed)")
	}
	return nil
}

func CheckKVM() error {
	f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return errors.New("/dev/kvm does not exist: enable virtualisation in the firmware settings and load the kvm module")
	case errors.Is(err, os.ErrPermission):
		return errors.New("no access to /dev/kvm: add yourself to the kvm group (sudo usermod -aG kvm $USER) and log in again")
	case err != nil:
		return err
	}
	return f.Close()
}
