package image

import (
	"fmt"
	"io"
	"os"
	"time"

	"golang.org/x/term"
)

// progress reports a download on a terminal; elsewhere it stays silent.
type progress struct {
	out         io.Writer
	total, done int64
	last        time.Time
}

func (p *progress) Write(b []byte) (int, error) {
	p.done += int64(len(b))
	if time.Since(p.last) > 200*time.Millisecond {
		p.last = time.Now()
		p.print()
	}
	return len(b), nil
}

func (p *progress) print() {
	f, ok := p.out.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return
	}
	if p.total > 0 {
		fmt.Fprintf(f, "\r\033[K  %d / %d MiB (%d%%)", p.done>>20, p.total>>20, p.done*100/p.total)
	} else {
		fmt.Fprintf(f, "\r\033[K  %d MiB", p.done>>20)
	}
}

func (p *progress) finish() {
	p.print()
	if f, ok := p.out.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fmt.Fprintln(f)
	}
}
