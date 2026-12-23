package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func serve(t *testing.T) http.Handler {
	t.Helper()
	outside := t.TempDir()
	dir := t.TempDir()
	for name, text := range map[string]string{
		filepath.Join(outside, "secret"):    "top secret",
		filepath.Join(dir, "a b?#.txt"):     "<script>alert(1)</script>",
		filepath.Join(dir, "sub", "x.html"): "<h1>hi</h1>",
		filepath.Join(dir, "data.bin"):      "\x00\x01",
		filepath.Join(dir, "long.txt"):      "x" + strings.Repeat("é", maxText/2),
	} {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(dir, "escape")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return handler(root)
}

func get(h http.Handler, url string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
	return w
}

func TestPages(t *testing.T) {
	h := serve(t)
	for _, c := range []struct {
		url, want string
		code      int
	}{
		{"/", `href="/a%20b%3F%23.txt"`, 200},
		{"/", `href="/sub"`, 200},
		{"/", "<title>files</title>", 200},
		{"/sub", "x.html", 200},
		{"/sub/", "x.html", 200},
		{"/a%20b%3F%23.txt", "&lt;script&gt;alert(1)", 200},
		{"/sub/x.html?raw", "<h1>hi</h1>", 200},
		{"/data.bin", "cannot be shown", 200},
		{"/long.txt", "Only the first", 200},
		{"/-/style.css", "body", 200},
		{"/missing", "not found", 404},
		{"/escape", "not found", 404},
		{"/escape?raw", "not found", 404},
	} {
		w := get(h, c.url)
		if w.Code != c.code || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("GET %s: got %d without %q:\n%.2000s", c.url, w.Code, c.want, w.Body)
		}
	}
	if strings.Contains(get(h, "/").Body.String(), "escape") {
		t.Error("lists a link that leads out of the directory")
	}
}

func TestPathsCannotEscape(t *testing.T) {
	h := serve(t)
	for _, p := range []string{"/../secret", "/%2e%2e/secret", "/sub/..%2f..%2fsecret", "/..%2f..%2f..%2f..%2fetc/passwd"} {
		if w := get(h, p); w.Code == 200 {
			t.Errorf("GET %s: %d", p, w.Code)
		}
	}
}

func TestFilesAreInert(t *testing.T) {
	h := serve(t)
	w := get(h, "/sub/x.html?raw")
	if p := w.Header().Get("Content-Security-Policy"); !strings.Contains(p, "sandbox") {
		t.Errorf("raw files are served with policy %q", p)
	}
	w = get(h, "/a%20b%3F%23.txt?download")
	if d := w.Header().Get("Content-Disposition"); !strings.HasPrefix(d, "attachment") {
		t.Errorf("downloads have disposition %q", d)
	}
}

func TestSize(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1536: "1.5 KiB", 5 << 30: "5.0 GiB"} {
		if got := size(n); got != want {
			t.Errorf("%d: got %q, want %q", n, got, want)
		}
	}
}
