// Package hosts keeps the names of VMs in a hosts file. Each VM has at most one
// line, marked with its ID; every other line is left as it is.
package hosts

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"go.virtualstaticvoid.com/bivvy/internal/config"
)

const marker = "bivvy: "

// Entry is the line of one VM. Without names, the VM has no line.
type Entry struct {
	ID      string
	Address string
	Names   []string
}

func (e Entry) String() string {
	return fmt.Sprintf("%s %s # %s%s", e.Address, strings.Join(e.Names, " "), marker, e.ID)
}

// Check validates an entry, whatever its source: root writes it to a file that
// the whole system relies on.
func (e Entry) Check() error {
	if err := config.CheckID(e.ID); err != nil {
		return err
	}
	if len(e.Names) == 0 {
		return nil
	}
	if err := config.CheckAddress(e.Address); err != nil {
		return err
	}
	for _, n := range e.Names {
		if err := config.CheckDomain(n); err != nil {
			return err
		}
	}
	return nil
}

type line struct {
	number int
	text   string // with its newline
	Entry         // the ID is empty for lines that are not bivvy's
}

func parse(text string) []line {
	var lines []line
	for s := range strings.Lines(text) {
		l := line{number: len(lines) + 1, text: s}
		content, comment, _ := strings.Cut(s, "#")
		if id, ok := strings.CutPrefix(strings.TrimSpace(comment), marker); ok {
			l.ID = strings.TrimSpace(id)
		}
		if f := strings.Fields(content); len(f) > 0 {
			l.Address, l.Names = f[0], f[1:]
		}
		lines = append(lines, l)
	}
	return lines
}

func Managed(text string) []string {
	var ids []string
	for _, l := range parse(text) {
		if l.ID != "" && !slices.Contains(ids, l.ID) {
			ids = append(ids, l.ID)
		}
	}
	return ids
}

func Apply(text string, entries []Entry) (string, error) {
	wanted := map[string]Entry{}
	for _, e := range entries {
		if err := e.Check(); err != nil {
			return "", err
		}
		wanted[e.ID] = e
	}
	lines := parse(text)

	// Leave out names that the user's own lines already give the right address.
	taken := map[string]line{}
	for _, l := range lines {
		if _, replaced := wanted[l.ID]; replaced {
			continue
		}
		for _, n := range l.Names {
			n = strings.ToLower(n)
			if _, ok := taken[n]; !ok { // the first line is the one that counts
				taken[n] = l
			}
		}
	}
	add := map[string]string{}
	for _, e := range entries {
		e.Names = slices.Clone(e.Names)
		var names []string
		for _, n := range e.Names {
			l, ok := taken[n]
			switch {
			case !ok:
				names = append(names, n)
				taken[n] = line{Entry: e}
			case l.ID != "":
				return "", fmt.Errorf("%s cannot have the domain %s: it belongs to %s", e.ID, n, l.ID)
			case l.Address != e.Address:
				return "", fmt.Errorf("%s cannot have the domain %s: line %d of the hosts file gives it the address %s, not %s", e.ID, n, l.number, l.Address, e.Address)
			}
		}
		if e.Names = names; len(names) > 0 {
			add[e.ID] = e.String() + "\n"
		}
	}

	var out strings.Builder
	for _, l := range lines {
		if _, replaced := wanted[l.ID]; !replaced {
			out.WriteString(l.text)
			continue
		}
		out.WriteString(add[l.ID])
		delete(add, l.ID) // drop any repetition of the line
	}
	for _, e := range entries {
		if s := add[e.ID]; s != "" {
			if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") {
				out.WriteString("\n")
			}
			out.WriteString(s)
			delete(add, e.ID)
		}
	}
	return out.String(), nil
}

// Update applies entries to the file at path. It writes in place, to keep the
// file's owner, mode and security label, after saving a copy beside it.
func Update(path string, entries []Entry) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		return err
	}
	old, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	text, err := Apply(string(old), entries)
	if err != nil || text == string(old) {
		return err
	}
	if err := os.WriteFile(path+".bivvy.bak", old, 0o644); err != nil {
		return err
	}
	if _, err := f.WriteAt([]byte(text), 0); err != nil {
		return err
	}
	if err := f.Truncate(int64(len(text))); err != nil {
		return err
	}
	return f.Sync()
}
