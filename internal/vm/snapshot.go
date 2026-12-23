package vm

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"go.virtualstaticvoid.com/bivvy/internal/config"
	"go.virtualstaticvoid.com/bivvy/internal/disk"
)

type Snapshot struct {
	Name        string    `json:"name"`
	Created     time.Time `json:"created"`
	Provisioned bool      `json:"provisioned"`
}

func (v *VM) snapshotFile(name, ext string) string {
	return filepath.Join(dir(v.ID), "snapshots", name+ext)
}

func (v *VM) Snapshots() ([]Snapshot, error) {
	files, err := filepath.Glob(v.snapshotFile("*", ".json"))
	if err != nil {
		return nil, err
	}
	var out []Snapshot
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var s Snapshot
		if err := json.Unmarshal(b, &s); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b Snapshot) int { return a.Created.Compare(b.Created) })
	return out, nil
}

func (v *VM) snapshot(name string) (Snapshot, error) {
	all, err := v.Snapshots()
	if err != nil {
		return Snapshot{}, err
	}
	for _, s := range all {
		if s.Name == name {
			return s, nil
		}
	}
	return Snapshot{}, fmt.Errorf("%s has no snapshot %q", v.ID, name)
}

func stoppedVM(id string) (*VM, func(), error) {
	unlock, err := lock(id)
	if err != nil {
		return nil, nil, err
	}
	v, err := Load(id)
	if err == nil && v.Running() {
		err = fmt.Errorf("%s is running: stop it first", id)
	}
	if err != nil {
		unlock()
		return nil, nil, err
	}
	return v, unlock, nil
}

func CreateSnapshot(id, name string) error {
	if err := config.CheckName("snapshot", name); err != nil {
		return err
	}
	v, unlock, err := stoppedVM(id)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := v.snapshot(name); err == nil {
		return fmt.Errorf("%s already has a snapshot %q", id, name)
	}
	if err := os.MkdirAll(filepath.Dir(v.snapshotFile(name, "")), 0o700); err != nil {
		return err
	}
	if err := disk.Copy(v.diskPath(), v.snapshotFile(name, ".qcow2")); err != nil {
		return err
	}
	b, err := json.Marshal(Snapshot{Name: name, Created: time.Now(), Provisioned: v.Provisioned})
	if err != nil {
		return err
	}
	// Written last: a snapshot without this file does not exist.
	return os.WriteFile(v.snapshotFile(name, ".json"), b, 0o600)
}

func RestoreSnapshot(id, name string) error {
	v, unlock, err := stoppedVM(id)
	if err != nil {
		return err
	}
	defer unlock()
	s, err := v.snapshot(name)
	if err != nil {
		return err
	}
	if err := disk.Copy(v.snapshotFile(name, ".qcow2"), v.diskPath()); err != nil {
		return err
	}
	v.Provisioned = s.Provisioned
	return v.save()
}

// DeleteSnapshot removes a snapshot. The VM may be running.
func DeleteSnapshot(id, name string) error {
	unlock, err := lock(id)
	if err != nil {
		return err
	}
	defer unlock()
	v, err := Load(id)
	if err != nil {
		return err
	}
	if _, err := v.snapshot(name); err != nil {
		return err
	}
	return errors.Join(os.Remove(v.snapshotFile(name, ".json")), os.Remove(v.snapshotFile(name, ".qcow2")))
}
