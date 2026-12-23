package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.virtualstaticvoid.com/bivvy/internal/config"
	"go.virtualstaticvoid.com/bivvy/internal/hosts"
)

func TestEntryArguments(t *testing.T) {
	for _, e := range []hosts.Entry{
		{ID: "a-b", Address: "127.0.2.1", Names: []string{"x.local", "y.x.local"}},
		{ID: "gone"},
	} {
		got, err := parseEntry(formatEntry(e))
		if err != nil || !reflect.DeepEqual(got, e) {
			t.Errorf("%+v became %+v, %v", e, got, err)
		}
	}
	for _, s := range []string{
		"", "a", "=127.0.0.1,x", "a=127.0.0.1", "a=8.8.8.8,x.local", "a=127.0.0.1,localhost",
		"a=127.0.0.1,x y", "a=127.0.0.1,x\n1.1.1.1 z", "a=127.0.0.1,", "../a=127.0.0.1,x",
	} {
		if e, err := parseEntry(s); err == nil {
			t.Errorf("accepted %q as %+v", s, e)
		}
	}
}

func TestURLFor(t *testing.T) {
	for want, p := range map[string]config.Port{
		"http://x.local":       {Host: 80, Guest: 8080},
		"https://x.local":      {Host: 443, Guest: 443},
		"http://x.local:8081":  {Host: 8081, Guest: 80},
		"https://x.local:8443": {Host: 8443, Guest: 443},
		"x.local:5432":         {Host: 5432, Guest: 5432},
	} {
		if got := urlFor("x.local", p); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestUnmanagedHosts(t *testing.T) {
	sandbox(t)
	fakeImage(t)
	path := filepath.Join(t.TempDir(), "hosts")
	t.Setenv("BIVVY_HOSTS_FILE", path)
	const mine, old = "127.0.0.1 localhost\n", "127.0.2.1 x.test # bivvy: app-web\n"
	set := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(what, want string) {
		t.Helper()
		if b, err := os.ReadFile(path); err != nil || string(b) != want {
			t.Errorf("%s: got %q, %v", what, b, err)
		}
	}
	name := func() string {
		t.Helper()
		ts, err := targets(nil)
		if err != nil {
			t.Fatal(err)
		}
		var log bytes.Buffer
		if err := nameTargets(t.Context(), ts, &log); err != nil {
			t.Fatal(err)
		}
		return log.String()
	}
	const text = "name: app\ndefaults: {image: ./base.img, manage_hosts: false}\nvms: {web: {address: 127.0.2.1, domains: [x.test]}}\n"
	project(t, text)

	set(mine)
	if log := name(); log != "" {
		t.Errorf("before a start: %q", log)
	}
	check("before a start", mine)
	if out, err := run(t, "hosts", "--print"); err != nil || out != "" {
		t.Errorf("printed %q, %v", out, err)
	}

	set(mine + old)
	if log := name(); !strings.Contains(log, `run "bivvy hosts" to remove it`) {
		t.Errorf("with an old line: %q", log)
	}
	check("with an old line", mine+old)

	if _, err := run(t, "create"); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, "destroy", "-f"); err != nil || !strings.Contains(out, `run "bivvy hosts"`) {
		t.Errorf("destroy: %q, %v", out, err)
	}
	check("after destroy", mine+old)
	if _, err := run(t, "hosts"); err != nil {
		t.Fatal(err)
	}
	check(`after "bivvy hosts"`, mine)

	project(t, strings.Replace(text, "domains:", "manage_hosts: true, domains:", 1))
	name()
	check("managed again", mine+old)
}
