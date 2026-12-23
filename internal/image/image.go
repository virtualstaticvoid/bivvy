// Package image finds, downloads and caches stock cloud images.
package image

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"golang.org/x/sys/unix"

	"go.virtualstaticvoid.com/bivvy/internal/disk"
	"go.virtualstaticvoid.com/bivvy/internal/paths"
)

//go:embed images.yaml
var builtin []byte

type Source struct {
	URL       string `yaml:"url"`
	Checksums string `yaml:"checksums"`
	SHA256    string `yaml:"sha256"`
}

// Image is a cached image. The file never changes once it is in the cache.
type Image struct {
	Digest   string    `json:"digest"`             // SHA-256 of the file
	Checksum string    `json:"checksum,omitempty"` // as published, SHA-256 or SHA-512
	Ref      string    `json:"ref"`
	Source   string    `json:"source"`
	Format   string    `json:"format"`
	Size     uint64    `json:"size"` // virtual size
	Pulled   time.Time `json:"pulled"`
}

func (i Image) Path() string     { return filepath.Join(paths.Images(), i.Digest+".img") }
func (i Image) metaPath() string { return filepath.Join(paths.Images(), i.Digest+".json") }

func Catalogue() (map[string]Source, error) {
	all := map[string]Source{}
	if err := yaml.UnmarshalWithOptions(builtin, &all, yaml.Strict()); err != nil {
		return nil, fmt.Errorf("built-in images: %w", err)
	}
	file := filepath.Join(paths.Config(), "images.yaml")
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return all, nil
	}
	if err != nil {
		return nil, err
	}
	var own map[string]Source
	if err := yaml.UnmarshalWithOptions(b, &own, yaml.Strict()); err != nil {
		return nil, fmt.Errorf("%s:\n%s", file, yaml.FormatError(err, false, true))
	}
	for ref, s := range own {
		all[ref] = s
	}
	return all, nil
}

// lookup turns a reference into a source: a catalogue name, a URL with an
// optional "#sha256=..." suffix, or the absolute path of a local file.
func lookup(ref string) (Source, error) {
	if strings.HasPrefix(ref, "https://") || strings.HasPrefix(ref, "http://") {
		u, digest, _ := strings.Cut(ref, "#sha256=")
		if digest == "" && strings.HasPrefix(u, "http://") {
			return Source{}, fmt.Errorf("refusing to download %s over plain HTTP without a checksum: add #sha256=<digest>", u)
		}
		return Source{URL: u, SHA256: strings.ToLower(digest)}, nil
	}
	if filepath.IsAbs(ref) {
		return Source{URL: ref}, nil
	}
	all, err := Catalogue()
	if err != nil {
		return Source{}, err
	}
	s, ok := all[ref]
	if !ok {
		names := make([]string, 0, len(all))
		for n := range all {
			names = append(names, n)
		}
		slices.Sort(names)
		return Source{}, fmt.Errorf("unknown image %q: use one of %s, or a URL or file path (./image.qcow2)", ref, strings.Join(names, ", "))
	}
	return s, nil
}

// Cached lists the images in the cache, newest first.
func Cached() ([]Image, error) {
	files, err := filepath.Glob(filepath.Join(paths.Images(), "*.json"))
	if err != nil {
		return nil, err
	}
	var out []Image
	for _, f := range files {
		b, err := os.ReadFile(f)
		if errors.Is(err, os.ErrNotExist) {
			continue // removed meanwhile
		}
		if err != nil {
			return nil, err
		}
		var img Image
		if err := json.Unmarshal(b, &img); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		if _, err := os.Stat(img.Path()); err == nil {
			out = append(out, img)
		}
	}
	slices.SortFunc(out, func(a, b Image) int { return b.Pulled.Compare(a.Pulled) })
	return out, nil
}

// Get returns the newest cached image for ref, pulling it if there is none.
func Get(ctx context.Context, ref string, log io.Writer) (Image, error) {
	cached, err := Cached()
	if err != nil {
		return Image{}, err
	}
	for _, img := range cached {
		if img.Ref == ref {
			return img, nil
		}
	}
	return Pull(ctx, ref, log)
}

// Pull makes sure that the cache holds the current version of ref.
func Pull(ctx context.Context, ref string, log io.Writer) (Image, error) {
	src, err := lookup(ref)
	if err != nil {
		return Image{}, err
	}
	if err := os.MkdirAll(paths.Images(), 0o755); err != nil {
		return Image{}, err
	}
	unlock, err := lock()
	if err != nil {
		return Image{}, err
	}
	defer unlock()

	want := src.SHA256
	if src.Checksums != "" {
		if want, err = remoteChecksum(ctx, src); err != nil {
			return Image{}, err
		}
	}
	cached, err := Cached()
	if err != nil {
		return Image{}, err
	}
	for _, img := range cached {
		if want != "" && (img.Digest == want || img.Checksum == want) {
			fmt.Fprintf(log, "%s is up to date\n", ref)
			img.Ref, img.Pulled = ref, time.Now()
			return img, writeMeta(img)
		}
	}

	in, size, err := open(ctx, src.URL)
	if err != nil {
		return Image{}, err
	}
	defer in.Close()
	fmt.Fprintf(log, "Pulling %s from %s\n", ref, src.URL)
	if want == "" && !filepath.IsAbs(src.URL) {
		fmt.Fprintln(log, "Warning: no checksum was given, so the image cannot be verified")
	}

	// A fixed name lets the next pull reuse the space after an interruption;
	// the lock keeps it private.
	tmp := filepath.Join(paths.Images(), "download.part")
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return Image{}, err
	}
	defer os.Remove(tmp) // no effect once renamed
	defer out.Close()
	h256, h512 := sha256.New(), sha512.New()
	writers := []io.Writer{out, h256}
	if len(want) == sha512.Size*2 {
		writers = append(writers, h512)
	}
	p := &progress{out: log, total: size}
	_, err = io.Copy(io.MultiWriter(append(writers, p)...), in)
	p.finish()
	if err != nil {
		return Image{}, fmt.Errorf("pull %s: %w", ref, err)
	}
	if err := out.Close(); err != nil {
		return Image{}, err
	}
	digest := hex.EncodeToString(h256.Sum(nil))
	if want != "" {
		h := h256
		if len(want) == sha512.Size*2 {
			h = h512
		}
		if got := hex.EncodeToString(h.Sum(nil)); got != want {
			return Image{}, fmt.Errorf("pull %s: checksum mismatch: got %s, want %s", ref, got, want)
		}
	}
	info, err := disk.Inspect(tmp)
	if err != nil {
		return Image{}, fmt.Errorf("pull %s: %w", ref, err)
	}
	img := Image{Digest: digest, Checksum: want, Ref: ref, Source: src.URL, Format: info.Format, Size: info.Size, Pulled: time.Now()}
	if err := os.Chmod(tmp, 0o444); err != nil {
		return Image{}, err
	}
	if err := os.Rename(tmp, img.Path()); err != nil {
		return Image{}, err
	}
	return img, writeMeta(img)
}

func Remove(img Image) error {
	unlock, err := lock()
	if err != nil {
		return err
	}
	defer unlock()
	return errors.Join(os.Remove(img.Path()), os.Remove(img.metaPath()))
}

func lock() (func(), error) {
	f, err := os.OpenFile(filepath.Join(paths.Images(), ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

func writeMeta(img Image) error {
	b, err := json.MarshalIndent(img, "", "  ")
	if err != nil {
		return err
	}
	tmp := img.metaPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, img.metaPath())
}

func open(ctx context.Context, source string) (io.ReadCloser, int64, error) {
	if filepath.IsAbs(source) {
		f, err := os.Open(source)
		if err != nil {
			return nil, 0, err
		}
		st, err := f.Stat()
		if err != nil {
			f.Close()
			return nil, 0, err
		}
		return f, st.Size(), nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, 0, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, 0, fmt.Errorf("%s: %s", source, resp.Status)
	}
	return resp.Body, resp.ContentLength, nil
}

func remoteChecksum(ctx context.Context, src Source) (string, error) {
	in, _, err := open(ctx, src.Checksums)
	if err != nil {
		return "", err
	}
	defer in.Close()
	u, err := url.Parse(src.URL)
	if err != nil {
		return "", err
	}
	sum, err := findChecksum(io.LimitReader(in, 10<<20), path.Base(u.Path))
	if err != nil {
		return "", fmt.Errorf("%s: %w", src.Checksums, err)
	}
	return sum, nil
}

var (
	gnuSum = regexp.MustCompile(`^([0-9a-fA-F]+) [ *](.+)$`)
	bsdSum = regexp.MustCompile(`^SHA(?:256|512) \((.+)\) = ([0-9a-fA-F]+)$`)
)

// findChecksum finds file in a checksum list in either the GNU or BSD format.
func findChecksum(r io.Reader, file string) (string, error) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		var name, sum string
		if m := gnuSum.FindStringSubmatch(line); m != nil {
			sum, name = m[1], m[2]
		} else if m := bsdSum.FindStringSubmatch(line); m != nil {
			name, sum = m[1], m[2]
		}
		if strings.TrimPrefix(name, "./") == file && (len(sum) == sha256.Size*2 || len(sum) == sha512.Size*2) {
			return strings.ToLower(sum), nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("no checksum for %s", file)
}
