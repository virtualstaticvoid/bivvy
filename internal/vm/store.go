// Package vm manages the state and lifecycle of VMs.
package vm

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"golang.org/x/sys/unix"

	"go.virtualstaticvoid.com/bivvy/internal/config"
	"go.virtualstaticvoid.com/bivvy/internal/image"
	"go.virtualstaticvoid.com/bivvy/internal/paths"
	"go.virtualstaticvoid.com/bivvy/internal/sshx"
)

var ErrNotFound = errors.New("VM does not exist")

type VM struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Project     string        `json:"project,omitempty"` // directory of the project file
	Spec        config.Spec   `json:"spec"`
	Image       image.Image   `json:"image"`
	SeedDigest  string        `json:"seed_digest,omitempty"` // of the cloud_init file
	MAC         string        `json:"mac"`
	SSHPort     int           `json:"ssh_port"`
	Published   []config.Port `json:"published,omitempty"` // Spec.Ports as they were at the last start
	Created     time.Time     `json:"created"`
	Provisioned bool          `json:"provisioned"`
}

type Definition struct {
	ID      string
	Name    string
	Project string
	Spec    config.Spec
}

func dir(id string) string { return filepath.Join(paths.VMs(), id) }

func (v *VM) file(name string) string { return filepath.Join(dir(v.ID), name) }

func (v *VM) diskPath() string { return v.file("disk.qcow2") }

func (v *VM) ConsoleLog() string { return v.file("console.log") }

func (v *VM) SSH() sshx.Target {
	return sshx.Target{
		ID: v.ID, User: v.Spec.User, Address: v.Spec.Address, Port: v.SSHPort,
		KeyFile: v.file("id_ed25519"), KnownHosts: v.file("known_hosts"),
	}
}

// Ports returns the published ports with the host ports that are really used.
func (v *VM) Ports() []config.Port {
	if len(v.Published) != len(v.Spec.Ports) { // not started yet
		return v.Spec.Ports
	}
	return v.Published
}

func Load(id string) (*VM, error) {
	b, err := os.ReadFile(filepath.Join(dir(id), "vm.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", id, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	var v VM
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, fmt.Errorf("%s: %w", id, err)
	}
	if v.Spec.Address == "" { // a vm.json need not have one
		v.Spec.Address = config.DefaultAddress
	}
	return &v, nil
}

func List() ([]*VM, error) {
	files, err := filepath.Glob(filepath.Join(paths.VMs(), "*", "vm.json"))
	if err != nil {
		return nil, err
	}
	var out []*VM
	for _, f := range files {
		v, err := Load(filepath.Base(filepath.Dir(f)))
		if errors.Is(err, ErrNotFound) {
			continue // destroyed meanwhile
		}
		if err != nil {
			return nil, err
		}
		if v.ID == filepath.Base(filepath.Dir(f)) { // skips VMs that are being created
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (v *VM) saveIn(dir string) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "vm.json.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "vm.json"))
}

func (v *VM) save() error { return v.saveIn(dir(v.ID)) }

// lock serialises commands that change the same VM.
func lock(id string) (unlock func(), err error) {
	if err := os.MkdirAll(paths.Locks(), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(paths.Locks(), id), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, fmt.Errorf("%s: another bivvy command is working on this VM", id)
		}
		return nil, err
	}
	return func() { f.Close() }, nil
}

// lockPorts makes choosing an SSH port and saving the choice one step, so that
// VMs created at the same time get different ports.
func lockPorts() (unlock func(), err error) {
	if err := os.MkdirAll(paths.Locks(), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(paths.Locks(), ".ports"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// The supervisor holds a lock on run.lock for as long as the VM runs. The
// kernel drops it however the supervisor ends, so it cannot go stale.

func wholeFile(kind int16) *unix.Flock_t { return &unix.Flock_t{Type: kind} }

func holdRunLock(id string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir(id), "run.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.FcntlFlock(f.Fd(), unix.F_OFD_SETLK, wholeFile(unix.F_WRLCK)); err != nil {
		f.Close()
		return nil, fmt.Errorf("%s is already running", id)
	}
	return f, nil
}

func (v *VM) Running() bool {
	f, err := os.OpenFile(v.file("run.lock"), os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	// Only ask: taking the lock could make a starting supervisor fail.
	l := wholeFile(unix.F_WRLCK)
	return unix.FcntlFlock(f.Fd(), unix.F_OFD_GETLK, l) == nil && l.Type != unix.F_UNLCK
}

func (v *VM) State() string {
	if v.Running() {
		return "running"
	}
	return "stopped"
}
