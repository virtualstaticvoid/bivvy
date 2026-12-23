// Command files lets a browser list a directory and view the files in it.
package main

import (
	"bytes"
	"cmp"
	"embed"
	"flag"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

//go:embed web
var web embed.FS

var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"size": size,
}).ParseFS(web, "web/*.html"))

const (
	maxText = 1 << 20 // longer files are cut off in the viewer

	pagePolicy = "default-src 'none'; style-src 'self'; script-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	// Files may be anything, so a browser that opens one must not run it.
	filePolicy = "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox"
)

func main() {
	dir := flag.String("dir", ".", "directory to serve")
	addr := flag.String("addr", "127.0.0.1:8080", "address to listen on")
	flag.Parse()

	root, err := os.OpenRoot(*dir)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("serving %s on %s", *dir, *addr)
	srv := &http.Server{Addr: *addr, Handler: handler(root), ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

// handler serves the files below root. An os.Root refuses paths and symbolic
// links that lead out of it.
func handler(root *os.Root) http.Handler {
	assets, err := fs.Sub(web, "web")
	if err != nil {
		panic(err)
	}
	b := &browser{root}
	mux := http.NewServeMux()
	mux.Handle("GET /-/", http.StripPrefix("/-/", http.FileServerFS(assets)))
	mux.HandleFunc("GET /{path...}", b.serve)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", pagePolicy)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	})
}

type browser struct{ root *os.Root }

type link struct{ Name, URL string }

type entry struct {
	link
	Dir      bool
	Size     int64
	Modified time.Time
}

type page struct {
	Title    string
	Crumbs   []link
	Entries  []entry // of a directory
	File     *entry  // unless it is a directory
	Kind     string  // of the file: "text", "image" or "other"
	Text     string
	CutShort bool
}

func (b *browser) serve(w http.ResponseWriter, r *http.Request) {
	name := path.Clean("/" + r.PathValue("path"))[1:]
	if name == "" {
		name = "."
	}
	info, err := b.root.Stat(name)
	// Opening a pipe or a device could block.
	if err != nil || !info.IsDir() && !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	f, err := b.root.Open(name)
	if err != nil {
		http.Error(w, "This file cannot be read.", http.StatusForbidden)
		return
	}
	defer f.Close()

	query := r.URL.Query()
	p := page{Crumbs: crumbs(name)}
	p.Title = p.Crumbs[len(p.Crumbs)-1].Name
	switch {
	case info.IsDir():
		p.Entries, err = b.list(f, name)
	case query.Has("raw"), query.Has("download"):
		w.Header().Set("Content-Security-Policy", filePolicy)
		if query.Has("download") {
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": info.Name()}))
		}
		http.ServeContent(w, r, info.Name(), info.ModTime(), f)
		return
	default:
		p.File = &entry{link: link{info.Name(), urlOf(name)}, Size: info.Size(), Modified: info.ModTime()}
		err = p.view(f)
	}
	if err != nil {
		log.Printf("%s: %v", name, err)
		http.Error(w, "This file cannot be read.", http.StatusInternalServerError)
		return
	}
	var out bytes.Buffer
	if err := pages.ExecuteTemplate(&out, "page.html", p); err != nil {
		log.Print(err)
		http.Error(w, "Something went wrong.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = out.WriteTo(w)
}

func (b *browser) list(dir *os.File, name string) ([]entry, error) {
	files, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	entries := []entry{}
	for _, f := range files {
		full := path.Join(name, f.Name())
		// Stat follows links, and fails for those that lead out of the root.
		info, err := b.root.Stat(full)
		if err != nil || !info.IsDir() && !info.Mode().IsRegular() {
			continue
		}
		entries = append(entries, entry{link{f.Name(), urlOf(full)}, info.IsDir(), info.Size(), info.ModTime()})
	}
	slices.SortFunc(entries, func(a, b entry) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		return cmp.Or(
			cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
			cmp.Compare(a.Name, b.Name),
		)
	})
	return entries, nil
}

func (p *page) view(f io.Reader) error {
	if strings.HasPrefix(mime.TypeByExtension(strings.ToLower(path.Ext(p.File.Name))), "image/") {
		p.Kind = "image"
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(f, maxText+1))
	if err != nil {
		return err
	}
	if len(b) > maxText {
		b, p.CutShort = b[:maxText], true
		// Do not cut a character in half.
		for i := 1; i < utf8.UTFMax && !utf8.Valid(b[len(b)-i:]); i++ {
			if utf8.RuneStart(b[len(b)-i]) {
				b = b[:len(b)-i]
				break
			}
		}
	}
	p.Kind = "other"
	if utf8.Valid(b) && !bytes.ContainsRune(b, 0) {
		p.Kind, p.Text = "text", string(b)
	}
	return nil
}

func crumbs(name string) []link {
	links := []link{{"files", "/"}}
	if name == "." {
		return links
	}
	parts := strings.Split(name, "/")
	for i, part := range parts {
		links = append(links, link{part, urlOf(strings.Join(parts[:i+1], "/"))})
	}
	return links
}

func urlOf(name string) string {
	return (&url.URL{Path: "/" + name}).EscapedPath()
}

func size(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	v, unit := float64(n), -1
	for v >= 1024 && unit < 4 {
		v /= 1024
		unit++
	}
	return fmt.Sprintf("%.1f %ciB", v, "KMGTP"[unit])
}
