package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, text string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "setup.sh", "true")
	p, err := Load(write(t, dir, FileName, `
name: myapp
defaults: { image: debian:13, memory: 4G, ports: ["1:1"] }
vms:
  web:
    cpus: 4
    ports: ["8080:80"]
    mounts: [".:/workspace:ro"]
    provision:
      - inline: echo hi
      - path: ./setup.sh
        privileged: false
  db:
`))
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Names(); !reflect.DeepEqual(got, []string{"db", "web"}) {
		t.Errorf("names = %v", got)
	}
	want := Spec{
		Image: "debian:13", CPUs: 4, Memory: 4 << 30, Disk: 20 << 30, User: "bivvy", Address: "127.0.0.1",
		Ports:  []Port{{"127.0.0.1", 8080, 80, "tcp"}},
		Mounts: []Mount{{dir, "/workspace", true}},
		Provision: []Provisioner{
			{Inline: "echo hi", Privileged: true},
			{Path: filepath.Join(dir, "setup.sh")},
		},
	}
	if !reflect.DeepEqual(p.VMs["web"], want) {
		t.Errorf("got  %+v\nwant %+v", p.VMs["web"], want)
	}
	if db := p.VMs["db"]; len(db.Ports) != 1 || db.CPUs != 2 {
		t.Errorf("db did not inherit the defaults: %+v", db)
	}
}

func TestLoadEmptyFileHasOneVM(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "My_App")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p, err := Load(write(t, dir, FileName, "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "my-app" || p.VMs["default"].Image != DefaultImage {
		t.Errorf("got %+v", p)
	}
}

func TestAddress(t *testing.T) {
	p, err := Load(write(t, t.TempDir(), FileName, `
defaults: { address: 127.0.2.1, ports: ["80:80"] }
vms:
  a:
  b: { address: 127.0.3.1, ports: ["80:80", "0.0.0.0:81:81"] }
`))
	if err != nil {
		t.Fatal(err)
	}
	a, b := p.VMs["a"], p.VMs["b"]
	if a.Address != "127.0.2.1" || a.Ports[0].Bind != "127.0.2.1" {
		t.Errorf("a: %+v", a)
	}
	if b.Address != "127.0.3.1" || b.Ports[0].Bind != "127.0.3.1" || b.Ports[1].Bind != "0.0.0.0" {
		t.Errorf("b: %+v", b)
	}
}

func TestDomains(t *testing.T) {
	p, err := Load(write(t, t.TempDir(), FileName, "vms: {a: {domains: [API.my-app.local, api.my-app.local, app]}}"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(p.VMs["a"].Domains, " "); got != "api.my-app.local app" {
		t.Errorf("got %q", got)
	}
}

func TestManageHosts(t *testing.T) {
	p, err := Load(write(t, t.TempDir(), FileName, `
defaults: { manage_hosts: false }
vms: { a: , b: { manage_hosts: true } }
`))
	if err != nil {
		t.Fatal(err)
	}
	if !p.VMs["a"].UnmanagedHosts || p.VMs["b"].UnmanagedHosts {
		t.Errorf("got %+v", p.VMs)
	}
	if s, err := (VM{}).Resolve(t.TempDir()); err != nil || s.UnmanagedHosts {
		t.Errorf("not managed by default: %+v, %v", s, err)
	}
}

func TestLoadErrors(t *testing.T) {
	for text, want := range map[string]string{
		"vmz: {}":                                  "vmz",
		"name: Bad_Name":                           "invalid project name",
		"vms: {A: {}}":                             "invalid VM name",
		"vms: {a: {memory: 12}}":                   "invalid size",
		"vms: {a: {memory: 1M}}":                   "at least 256M",
		"vms: {a: {cpus: -1}}":                     "cpus must be",
		"vms: {a: {address: 0.0.0.0}}":             "invalid address",
		"vms: {a: {address: '::1'}}":               "invalid address",
		"vms: {a: {address: localhost}}":           "invalid address",
		"vms: {a: {user: root}}":                   "invalid user",
		"vms: {a: {domains: ['*.x.local']}}":       "no wildcards",
		"vms: {a: {domains: [x.localhost]}}":       "always take it for 127.0.0.1",
		"vms: {a: {domains: ['a b']}}":             "invalid domain",
		"vms: {a: {domains: ['1.2.3.4']}}":         "invalid domain",
		"vms: {a: {domains: ['a..b']}}":            "invalid domain",
		"defaults: {domains: [x.local]}":           "belongs to one VM",
		"vms: {a: {mounts: ['./nope:/x']}}":        "no such file",
		"vms: {a: {ports: ['1:2', '1:3']}}":        "published twice",
		"vms: {a: {mounts: ['.:/x', '.:/x']}}":     "mounted twice",
		"vms: {a: {provision: [{}]}}":              "provision step 1",
		"vms: {a: {cloud_init: nope}}":             "no such file",
		"vms: {a: {provision: [{path: missing}]}}": "no such file",
	} {
		_, err := Load(write(t, t.TempDir(), FileName, text))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", text, err, want)
		}
	}
}

func TestStarterIsValid(t *testing.T) {
	text := strings.Replace(Starter, "%s", DefaultImage, 1)
	if _, err := Load(write(t, t.TempDir(), FileName, text)); err != nil {
		t.Error(err)
	}
	// The commented examples must work once uncommented.
	text = strings.ReplaceAll(text, "\n    # ", "\n    ")
	if _, err := Load(write(t, t.TempDir(), FileName, text)); err != nil {
		t.Error(err)
	}
}

func TestFind(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "a", "b")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Find(sub); !errors.Is(err, ErrNoProject) {
		t.Errorf("got %v", err)
	}
	want := write(t, dir, FileName, "")
	if got, err := Find(sub); err != nil || got != want {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestParsePort(t *testing.T) {
	for text, want := range map[string]string{
		"8080:80":           "127.0.0.1:8080->80/tcp",
		"0.0.0.0:53:53/udp": "0.0.0.0:53->53/udp",
		"[::1]:80:8080":     "[::1]:80->8080/tcp",
	} {
		p, err := ParsePort(text, DefaultAddress)
		if err != nil || p.String() != want {
			t.Errorf("%s: got %s, %v", text, p, err)
		}
	}
	for _, text := range []string{"", "80", "0:80", "70000:80", "80:80/icmp", "host:80:80", "a:b", "1:2:3:4"} {
		if p, err := ParsePort(text, DefaultAddress); err == nil {
			t.Errorf("%q: accepted as %s", text, p)
		}
	}
}

func TestParseMount(t *testing.T) {
	dir := t.TempDir()
	if m, err := ParseMount(".:/x/", dir); err != nil || m != (Mount{dir, "/x", false}) {
		t.Errorf("got %+v, %v", m, err)
	}
	for _, text := range []string{"", ".", ".:x", ".:/", ".:/x:zz", ".:/a b", ".:/$(id)", ":/x"} {
		if m, err := ParseMount(text, dir); err == nil {
			t.Errorf("%q: accepted as %+v", text, m)
		}
	}
}

func TestParseSize(t *testing.T) {
	for text, want := range map[string]uint64{"512M": 512 << 20, "2G": 2 << 30, "1TiB": 1 << 40, "4 GB": 4 << 30} {
		if n, err := ParseSize(text); err != nil || n != want {
			t.Errorf("%s: got %d, %v", text, n, err)
		}
	}
	for _, text := range []string{"", "2", "G", "-1G", "1.5G", "99999999999G"} {
		if _, err := ParseSize(text); err == nil {
			t.Errorf("%q: accepted", text)
		}
	}
}
