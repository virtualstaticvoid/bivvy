package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"go.virtualstaticvoid.com/bivvy/internal/paths"
)

func setup(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
}

const mirror = `{"version": "v99.0", "url": "https://mirror.example/ch", "sha256": "CE7133BF535ED5A4E2A63EA1F26025445A5B1241F73DDFB81FF2FBCB2E803A59"}`

func write(t *testing.T, text string) {
	t.Helper()
	if err := os.MkdirAll(paths.Data(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.Downloads(), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDownloadsFile(t *testing.T) {
	setup(t)
	check := func(what string, vmmCustom, firmwareCustom bool) {
		t.Helper()
		vmm, firmware, err := Downloads()
		if err != nil {
			t.Errorf("%s: %v", what, err)
			return
		}
		for _, c := range []struct {
			got    Download
			def    release
			custom bool
		}{{vmm, defaultVMM, vmmCustom}, {firmware, defaultFirmware, firmwareCustom}} {
			want := c.def
			if c.custom {
				want = release{"v99.0", "https://mirror.example/ch", "ce7133bf535ed5a4e2a63ea1f26025445a5b1241f73ddfb81ff2fbcb2e803a59"}
			}
			if (release{c.got.Version, c.got.URL, c.got.SHA256}) != want || c.got.Custom != c.custom {
				t.Errorf("%s: got %+v", what, c.got)
			}
		}
	}
	check("no file", false, false)
	if _, err := os.Stat(paths.Downloads()); err == nil {
		t.Error("created the user's file")
	}
	write(t, "\n")
	check("empty file", false, false)
	write(t, "{}")
	check("no overrides", false, false)
	write(t, `{"cloud-hypervisor": `+mirror+`}`)
	check("one override", true, false)
	write(t, `{"cloud-hypervisor": `+mirror+`, "firmware": `+mirror+`}`)
	check("two overrides", true, true)
}

func TestInvalidDownloadsFile(t *testing.T) {
	setup(t)
	good := `{"firmware": ` + mirror + `}`
	for name, text := range map[string]string{
		"syntax":        "{",
		"trailing text": good + "}",
		"unknown name":  strings.Replace(good, "firmware", "bios", 1),
		"unknown field": strings.Replace(good, `"version"`, `"release"`, 1),
		"incomplete":    `{"firmware": {"version": "v1"}}`,
		"version":       strings.Replace(good, "v99.0", "../x", 1),
		"url":           strings.Replace(good, "https://", "file:///", 1),
		"sha256":        strings.Replace(good, "CE71", "", 1),
	} {
		write(t, text)
		if _, _, err := Downloads(); err == nil || !strings.Contains(err.Error(), paths.Downloads()) {
			t.Errorf("%s: got error %v", name, err)
		}
	}
}

func TestEnsure(t *testing.T) {
	setup(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.URL.Path)
	}))
	defer srv.Close()
	get := func(path, content string) error {
		sum := sha256.Sum256([]byte(content))
		d := Download{Name: "tool", Version: "v1", URL: srv.URL + path, SHA256: hex.EncodeToString(sum[:]), Mode: 0o755}
		file, err := d.Ensure(context.Background(), io.Discard)
		if err != nil {
			return err
		}
		if b, _ := os.ReadFile(file); string(b) != content {
			t.Errorf("got %q, want %q", b, content)
		}
		return nil
	}
	if err := get("/a", "/a"); err != nil {
		t.Error(err)
	}
	// The same version from elsewhere must not be served from the cache.
	if err := get("/b", "/b"); err != nil {
		t.Error(err)
	}
	if err := get("/c", "other"); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Errorf("wrong checksum: got error %v", err)
	}
}
