package vm

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"go.virtualstaticvoid.com/bivvy/internal/config"
	"go.virtualstaticvoid.com/bivvy/internal/image"
	"go.virtualstaticvoid.com/bivvy/internal/paths"
)

func newVM(t *testing.T) *VM {
	const id = "a"
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	src := filepath.Join(t.TempDir(), "base.img")
	b := make([]byte, 1<<20)
	b[510], b[511] = 0x55, 0xAA
	if err := os.WriteFile(src, b, 0o600); err != nil {
		t.Fatal(err)
	}
	spec, err := config.VM{Image: src}.Resolve("/")
	if err != nil {
		t.Fatal(err)
	}
	v, err := Create(t.Context(), Definition{ID: id, Name: id, Spec: spec}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestCreateAndDestroy(t *testing.T) {
	v := newVM(t)
	if _, err := Create(t.Context(), Definition{ID: "a", Name: "a", Spec: v.Spec}, io.Discard); err == nil {
		t.Error("created the same VM twice")
	}
	got, err := Load("a")
	if err != nil || got.MAC != v.MAC || got.SSHPort == 0 {
		t.Errorf("got %+v, %v", got, err)
	}
	for _, f := range []string{"id_ed25519", "seed.iso", "disk.qcow2", "vm.json"} {
		st, err := os.Stat(v.file(f))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %o", f, st.Mode().Perm())
		}
	}
	if st, _ := os.Stat(dir("a")); st.Mode().Perm() != 0o700 {
		t.Errorf("the VM directory has mode %o", st.Mode().Perm())
	}
	if !v.UsesImage(image.Image{Digest: v.Image.Digest}) {
		t.Error("the image could be removed while in use")
	}
	if err := Destroy(t.Context(), "a", io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := Load("a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v", err)
	}
	if left, _ := os.ReadDir(paths.VMs()); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestLoadWithoutAddress(t *testing.T) {
	v := newVM(t)
	v.Spec.Address = ""
	if err := v.save(); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(v.ID); err != nil || got.SSH().Address != config.DefaultAddress {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestDiskTooSmall(t *testing.T) {
	v := newVM(t)
	spec := v.Spec
	spec.Disk = 4096
	if _, err := Create(t.Context(), Definition{ID: "b", Name: "b", Spec: spec}, io.Discard); err == nil || !strings.Contains(err.Error(), "at least 1 MiB") {
		t.Errorf("got %v", err)
	}
}

func TestRunLock(t *testing.T) {
	v := newVM(t)
	if v.Running() {
		t.Error("a new VM is running")
	}
	f, err := holdRunLock("a")
	if err != nil {
		t.Fatal(err)
	}
	if !v.Running() {
		t.Error("the lock was not seen")
	}
	if _, err := holdRunLock("a"); err == nil {
		t.Error("two supervisors for one VM")
	}
	if err := CreateSnapshot("a", "s"); err == nil {
		t.Error("took a snapshot of a running VM")
	}
	f.Close()
	if v.Running() {
		t.Error("still running after the lock was released")
	}
}

func TestCommandLock(t *testing.T) {
	newVM(t)
	unlock, err := lock("a")
	if err != nil {
		t.Fatal(err)
	}
	if err := Destroy(t.Context(), "a", io.Discard); err == nil || !strings.Contains(err.Error(), "another bivvy command") {
		t.Errorf("got %v", err)
	}
	unlock()
}

func TestReap(t *testing.T) {
	v := newVM(t)
	if err := os.MkdirAll(v.runDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	ours, other := exec.Command("sleep", "60"), exec.Command("sleep", "60")
	for _, c := range []*exec.Cmd{ours, other} {
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
	}
	if err := v.recordProcesses([]int{ours.Process.Pid}); err != nil {
		t.Fatal(err)
	}
	// A record whose PID now belongs to someone else.
	b, _ := os.ReadFile(v.processFile())
	b = append(b[:len(b)-1], []byte(`,{"pid":`+strconv.Itoa(other.Process.Pid)+`,"start":"1"}]`)...)
	if err := os.WriteFile(v.processFile(), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := v.reap(); err != nil {
		t.Fatal(err)
	}
	if err := ours.Wait(); err == nil {
		t.Error("a leftover process was not killed")
	}
	if _, err := startTime(other.Process.Pid); err != nil {
		t.Error("killed an unrelated process")
	}
	_ = other.Process.Kill()
	_ = other.Wait()
}

func TestSnapshots(t *testing.T) {
	v := newVM(t)
	if err := CreateSnapshot("a", "clean"); err != nil {
		t.Fatal(err)
	}
	if err := CreateSnapshot("a", "clean"); err == nil {
		t.Error("overwrote a snapshot")
	}
	before, _ := os.ReadFile(v.diskPath())
	if err := os.WriteFile(v.diskPath(), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	v.Provisioned = true
	if err := v.save(); err != nil {
		t.Fatal(err)
	}
	if err := RestoreSnapshot("a", "clean"); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(v.diskPath()); string(after) != string(before) {
		t.Error("the disk was not restored")
	}
	if v, _ := Load("a"); v.Provisioned {
		t.Error("the VM would not be provisioned again")
	}
	if err := DeleteSnapshot("a", "clean"); err != nil {
		t.Fatal(err)
	}
	if err := RestoreSnapshot("a", "clean"); err == nil {
		t.Error("restored a deleted snapshot")
	}
}

func TestApply(t *testing.T) {
	v := newVM(t)
	s := v.Spec
	s.CPUs, s.Image = 8, "other"
	var log strings.Builder
	v.apply(s, &log)
	if v.Spec.CPUs != 8 || v.Spec.Image == "other" {
		t.Errorf("got %+v", v.Spec)
	}
	if !strings.Contains(log.String(), "new image only") || strings.Contains(log.String(), "disk size") {
		t.Errorf("got %q", log.String())
	}
}
