package hosts

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const system = "127.0.0.1\tlocalhost\n# a comment\n\n127.0.9.1   mine.test  Other.test # note\n"

func apply(t *testing.T, text string, entries ...Entry) string {
	t.Helper()
	got, err := Apply(text, entries)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func eq(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got\n%q\nwant\n%q", what, got, want)
	}
}

func TestApply(t *testing.T) {
	api := Entry{"p-api", "127.0.2.1", []string{"api.p.local", "p.local"}}
	web := Entry{"p-web", "127.0.3.1", []string{"web.p.local"}}
	const apiLine = "127.0.2.1 api.p.local p.local # bivvy: p-api\n"
	const webLine = "127.0.3.1 web.p.local # bivvy: p-web\n"

	both := apply(t, system, api, web)
	eq(t, "add", both, system+apiLine+webLine)
	eq(t, "add again", apply(t, both, api, web), both)
	eq(t, "add one again", apply(t, both, web), both)
	eq(t, "remove", apply(t, both, Entry{ID: "p-api"}, Entry{ID: "p-web"}), system)
	eq(t, "remove what is not there", apply(t, system, Entry{ID: "p-api"}), system)

	moved := api
	moved.Address = "127.0.4.1"
	eq(t, "change in place", apply(t, both, moved), system+strings.Replace(apiLine, "2.1", "4.1", 1)+webLine)
	eq(t, "no final newline", apply(t, "::1 x", web), "::1 x\n"+webLine)
	eq(t, "empty file", apply(t, "", web), webLine)
	eq(t, "repeated line", apply(t, webLine+system+webLine, web), webLine+system)

	// Two VMs can exchange names in one step.
	a, b := api, web
	a.Names, b.Names = web.Names, api.Names
	eq(t, "exchange", apply(t, both, a, b), system+a.String()+"\n"+b.String()+"\n")

	if ids := Managed(both); !slices.Equal(ids, []string{"p-api", "p-web"}) {
		t.Errorf("managed: %v", ids)
	}
}

func TestNamesInUse(t *testing.T) {
	own := Entry{"v", "127.0.9.1", []string{"other.test"}}
	eq(t, "already right", apply(t, system, own), system)
	own.Names = append(own.Names, "new.test")
	eq(t, "partly there", apply(t, system, own), system+"127.0.9.1 new.test # bivvy: v\n")

	own.Address = "127.0.2.1"
	if _, err := Apply(system, []Entry{own}); err == nil || !strings.Contains(err.Error(), "line 4") {
		t.Errorf("a name with another address: got error %v", err)
	}
	a, b := Entry{"a", "127.0.2.1", []string{"x.test"}}, Entry{"b", "127.0.2.1", []string{"x.test"}}
	if _, err := Apply("", []Entry{a, b}); err == nil {
		t.Error("two VMs got the same name")
	}
	if _, err := Apply(a.String()+"\n", []Entry{b}); err == nil {
		t.Error("took the name of another VM")
	}
}

func TestCheck(t *testing.T) {
	for _, e := range []Entry{
		{"a\nb", "127.0.0.1", []string{"x"}},
		{"v", "10.0.0.1", []string{"x"}},
		{"v", "127.0.0.1 evil", []string{"x"}},
		{"v", "127.0.0.1", []string{"x\n1.2.3.4 y"}},
		{"v", "127.0.0.1", []string{"x y"}},
	} {
		if _, err := Apply("", []Entry{e}); err == nil {
			t.Errorf("accepted %q", e)
		}
	}
}

func TestUpdate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts")
	if err := os.WriteFile(path, []byte(system), 0o640); err != nil {
		t.Fatal(err)
	}
	read := func(p string) string {
		b, _ := os.ReadFile(p)
		return string(b)
	}
	e := Entry{"v", "127.0.2.1", []string{"v.test"}}
	if err := Update(path, []Entry{{ID: "v"}}); err != nil || read(path+".bivvy.bak") != "" {
		t.Errorf("wrote without a change: %v", err)
	}
	if err := Update(path, []Entry{e}); err != nil {
		t.Fatal(err)
	}
	eq(t, "file", read(path), system+e.String()+"\n")
	eq(t, "copy", read(path+".bivvy.bak"), system)
	if err := Update(path, []Entry{{ID: "v"}}); err != nil {
		t.Fatal(err)
	}
	eq(t, "shorter file", read(path), system)
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o640 {
		t.Errorf("mode changed to %v", st.Mode())
	}
}
