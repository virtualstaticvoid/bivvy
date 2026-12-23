package image

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setup(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
}

func fakeDisk(fill string) []byte {
	b := make([]byte, 4096)
	copy(b[1024:], fill)
	b[510], b[511] = 0x55, 0xAA
	return b
}

func TestCatalogue(t *testing.T) {
	setup(t)
	all, err := Catalogue()
	if err != nil {
		t.Fatal(err)
	}
	for ref, s := range all {
		if !strings.HasPrefix(s.URL, "https://") || (s.Checksums == "" && s.SHA256 == "") {
			t.Errorf("%s cannot be verified: %+v", ref, s)
		}
	}
}

func TestLookup(t *testing.T) {
	setup(t)
	if s, err := lookup("https://x/a.img#sha256=AB"); err != nil || s != (Source{URL: "https://x/a.img", SHA256: "ab"}) {
		t.Errorf("got %+v, %v", s, err)
	}
	if _, err := lookup("http://x/a.img"); err == nil {
		t.Error("accepted an unverified plain HTTP download")
	}
	if _, err := lookup("nope:1"); err == nil || !strings.Contains(err.Error(), "ubuntu:26.04") {
		t.Errorf("got %v", err)
	}
}

func TestFindChecksum(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 128)
	list := "# comment\n" + a + " *one.img\n" + a + "  other-one.img\nSHA512 (two.img) = " + b + "\n"
	for file, want := range map[string]string{"one.img": a, "two.img": b, "ne.img": ""} {
		got, err := findChecksum(strings.NewReader(list), file)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%s: got %q, %v", file, got, err)
		}
	}
}

func TestPull(t *testing.T) {
	setup(t)
	content, downloads := fakeDisk("v1"), 0
	mux := http.NewServeMux()
	mux.HandleFunc("/a.img", func(w http.ResponseWriter, _ *http.Request) {
		downloads++
		_, _ = w.Write(content)
	})
	sum := func() string { s := sha256.Sum256(content); return hex.EncodeToString(s[:]) }
	listed := sum()
	mux.HandleFunc("/SUMS", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, listed+"  a.img\n")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	file := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "bivvy", "images.yaml")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("a:1: {url: "+srv.URL+"/a.img, checksums: "+srv.URL+"/SUMS}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	pull := func() (Image, error) { return Pull(t.Context(), "a:1", io.Discard) }
	first, err := pull()
	if err != nil {
		t.Fatal(err)
	}
	if first.Digest != listed || first.Format != "raw" || first.Size != 4096 {
		t.Errorf("got %+v", first)
	}
	if _, err := pull(); err != nil || downloads != 1 {
		t.Errorf("an unchanged image was downloaded %d times, %v", downloads, err)
	}

	content = fakeDisk("tampered")
	listed = strings.Repeat("0", 64)
	if _, err := pull(); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Errorf("got %v", err)
	}

	listed = sum()
	second, err := pull()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Get(t.Context(), "a:1", io.Discard); err != nil || got.Digest != second.Digest {
		t.Errorf("Get returned %+v, %v", got, err)
	}
	if all, _ := Cached(); len(all) != 2 {
		t.Errorf("%d images cached; the old one may still be in use", len(all))
	}
	if err := Remove(first); err != nil {
		t.Error(err)
	}
	if all, _ := Cached(); len(all) != 1 {
		t.Errorf("%d images cached after a removal", len(all))
	}
}

func TestPullLocalFile(t *testing.T) {
	setup(t)
	p := filepath.Join(t.TempDir(), "x.img")
	if err := os.WriteFile(p, []byte("not a disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Pull(t.Context(), p, io.Discard); err == nil {
		t.Error("accepted a file that is not a disk image")
	}
	if err := os.WriteFile(p, fakeDisk("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Pull(t.Context(), p, io.Discard); err != nil {
		t.Error(err)
	}
}
