package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"go.virtualstaticvoid.com/bivvy/internal/config"
	"go.virtualstaticvoid.com/bivvy/internal/vm"
)

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	c := newRoot()
	c.SetOut(&out)
	c.SetErr(&out)
	c.SetArgs(args)
	err := c.ExecuteContext(t.Context())
	return out.String(), err
}

func sandbox(t *testing.T) {
	t.Helper()
	for _, v := range []string{"XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(v, t.TempDir())
	}
	t.Chdir(t.TempDir())
}

func project(t *testing.T, text string) {
	t.Helper()
	if err := os.WriteFile(config.FileName, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func fakeImage(t *testing.T) {
	t.Helper()
	b := make([]byte, 1<<20)
	b[510], b[511] = 0x55, 0xAA
	if err := os.WriteFile("base.img", b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func wantErr(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("got %v, want %q", err, want)
	}
}

func TestInitAndValidate(t *testing.T) {
	sandbox(t)
	_, err := run(t, "validate")
	wantErr(t, err, "no bivvy.yaml found")
	if _, err := run(t, "init", "debian:13"); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, "validate"); err != nil || !strings.Contains(out, "is valid: default") {
		t.Errorf("got %q, %v", out, err)
	}
	_, err = run(t, "init")
	wantErr(t, err, "already exists")
}

func TestProjectWithoutBooting(t *testing.T) {
	sandbox(t)
	fakeImage(t)
	project(t, "name: app\ndefaults: {image: ./base.img}\nvms: {web: {ports: ['8080:80']}, db: {}}\n")

	if out, err := run(t, "status"); err != nil || strings.Count(out, "not created") != 2 {
		t.Errorf("got %q, %v", out, err)
	}
	_, err := run(t, "ssh")
	wantErr(t, err, "name one of db, web")
	_, err = run(t, "ssh", "web")
	wantErr(t, err, `run "bivvy up" first`)
	if _, err := run(t, "create"); err != nil {
		t.Fatal(err)
	}
	_, err = run(t, "exec", "web", "--", "true")
	wantErr(t, err, "app-web is not running")

	out, err := run(t, "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []row
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[1].ID != "app-web" || rows[1].State != "stopped" || rows[1].Ports[0] != "127.0.0.1:8080->80/tcp" {
		t.Errorf("got %+v", rows)
	}
	if rows[0].SSHPort == rows[1].SSHPort {
		t.Error("two VMs share an SSH port")
	}

	_, err = run(t, "image", "rm", rows[0].Image)
	wantErr(t, err, "in use by app-db")
	_, err = run(t, "destroy")
	wantErr(t, err, "use --force")

	// Another project with the same name must not touch these VMs.
	t.Chdir(t.TempDir())
	project(t, "name: app\nvms: {web: {}}\n")
	for _, args := range [][]string{{"destroy", "-f"}, {"up"}, {"stop"}, {"start"}} {
		_, err = run(t, args...)
		wantErr(t, err, "belongs to")
	}

	// Without a project, VMs go by their full IDs.
	t.Chdir(t.TempDir())
	if _, err := run(t, "destroy", "-f", "app-web", "app-db"); err != nil {
		t.Fatal(err)
	}
	if out, _ := run(t, "list", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("left: %s", out)
	}
}

func TestAdHoc(t *testing.T) {
	sandbox(t)
	fakeImage(t)
	_, err := run(t, "create", "--cpus", "4")
	wantErr(t, err, "--cpus needs --name")
	_, err = run(t, "up", "--no-hosts")
	wantErr(t, err, "--no-hosts needs --name")
	_, err = run(t, "up", "../../etc")
	wantErr(t, err, "invalid VM name")
	_, err = run(t, "up", "nope")
	wantErr(t, err, `no VM named "nope"`)
	if _, err := run(t, "create", "--name", "box", "--image", "./base.img", "-p", "8080:80", "-v", ".:/w:ro", "--domain", "x.test", "--no-hosts"); err != nil {
		t.Fatal(err)
	}
	if v, err := vm.Load("box"); err != nil || !v.Spec.UnmanagedHosts {
		t.Errorf("--no-hosts was ignored: %+v, %v", v, err)
	}
	if out, err := run(t, "status", "box"); err != nil || !strings.Contains(out, "/w:ro") {
		t.Errorf("got %q, %v", out, err)
	}
	if _, err := run(t, "destroy", "-f", "box"); err != nil {
		t.Error(err)
	}
}

func TestRemotePath(t *testing.T) {
	for arg, want := range map[string][2]string{
		"web:/tmp/a:b": {"web", "/tmp/a:b"}, ":x": {"", "x"},
	} {
		if name, path, ok := remotePath(arg); !ok || name != want[0] || path != want[1] {
			t.Errorf("%s: got %q %q %v", arg, name, path, ok)
		}
	}
	for _, arg := range []string{"file", "./a:b", "/a:b"} {
		if _, _, ok := remotePath(arg); ok {
			t.Errorf("%s: taken for a path in a VM", arg)
		}
	}
}
