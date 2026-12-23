package disk

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestCreateOverlay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "o.qcow2")
	const size = 20 << 30
	if err := CreateOverlay(path, "/images/base.img", "qcow2", size); err != nil {
		t.Fatal(err)
	}
	info, err := Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	if info != (Info{Format: "qcow2", Size: size}) {
		t.Fatalf("got %+v", info)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(b)%clusterSize != 0 {
		t.Errorf("file is not a whole number of clusters: %d", len(b))
	}
	var h header
	if err := binary.Read(bytes.NewReader(b), binary.BigEndian, &h); err != nil {
		t.Fatal(err)
	}
	if got := string(b[h.BackingOffset : h.BackingOffset+uint64(h.BackingSize)]); got != "/images/base.img" {
		t.Errorf("backing file = %q", got)
	}
	if h.L1Size != 40 { // each L1 entry covers 512 MiB
		t.Errorf("L1 entries = %d", h.L1Size)
	}
	if binary.Size(h) != headerSize {
		t.Errorf("header is %d bytes", binary.Size(h))
	}
	if err := CreateOverlay(path, "x", "raw", 1000); err == nil {
		t.Error("accepted a size that is not sector aligned")
	}
}

func TestInspect(t *testing.T) {
	dir := t.TempDir()
	raw := make([]byte, 4096)
	raw[510], raw[511] = 0x55, 0xAA
	for name, tc := range map[string]struct {
		data []byte
		want string
	}{
		"raw":   {raw, "raw"},
		"junk":  {make([]byte, 4096), ""},
		"short": {[]byte("x"), ""},
	} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, tc.data, 0o600); err != nil {
			t.Fatal(err)
		}
		info, err := Inspect(p)
		if (err != nil) != (tc.want == "") || info.Format != tc.want {
			t.Errorf("%s: got %+v, %v", name, info, err)
		}
	}
}

func TestCopyKeepsContents(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	want := make([]byte, 5<<20)
	copy(want[1<<20:], "start")
	copy(want[4<<20:], "end")
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, off := range []int64{1 << 20, 4 << 20} {
		if _, err := f.WriteAt(want[off:off+8], off); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Truncate(int64(len(want))); err != nil {
		t.Fatal(err)
	}
	f.Close()

	in, _ := os.Open(src)
	out, _ := os.Create(dst)
	if err := copySparse(in, out); err != nil {
		t.Fatal(err)
	}
	in.Close()
	out.Close()
	for range 2 { // first the sparse path, then whatever Copy picks
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("copy differs (%v)", err)
		}
		if err := Copy(src, dst); err != nil {
			t.Fatal(err)
		}
	}
}
