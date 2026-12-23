//go:build e2e

// Package e2e drives the real binary with real VMs. Run it with "task e2e".
package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

var env []string

const hostsFile = "127.0.0.1 localhost\n127.0.9.9 mine.test\n"

func TestMain(m *testing.M) {
	// A short path below /tmp: passt may write there and sockets fit.
	data, err := os.MkdirTemp("/tmp", "bvy")
	if err != nil {
		panic(err)
	}
	cache := filepath.Join(filepath.Dir(filepath.Dir(os.Getenv("BIVVY_BIN"))), ".cache", "e2e")
	env = append(os.Environ(), "XDG_DATA_HOME="+data, "XDG_CACHE_HOME="+cache, "XDG_CONFIG_HOME="+data,
		"BIVVY_HOSTS_FILE="+filepath.Join(data, "hosts"))
	if err := os.WriteFile(filepath.Join(data, "hosts"), []byte(hostsFile), 0o600); err != nil {
		panic(err)
	}
	code := m.Run()
	if code == 0 {
		os.RemoveAll(data)
	} else {
		fmt.Println("logs kept in", data)
	}
	os.Exit(code)
}

type project struct {
	t   *testing.T
	dir string
}

func newProject(t *testing.T, yaml string, files map[string]string) *project {
	t.Helper()
	p := &project{t, t.TempDir()}
	p.write("bivvy.yaml", yaml)
	for name, text := range files {
		p.write(name, text)
	}
	t.Cleanup(func() { _, _, _ = p.try("destroy", "-f") })
	return p
}

func (p *project) write(name, text string) {
	p.t.Helper()
	if err := os.WriteFile(filepath.Join(p.dir, name), []byte(text), 0o644); err != nil {
		p.t.Fatal(err)
	}
}

func (p *project) try(args ...string) (stdout string, code int, err error) {
	cmd := exec.Command(os.Getenv("BIVVY_BIN"), args...)
	cmd.Dir, cmd.Env = p.dir, env
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	err = cmd.Run()
	if err != nil {
		err = fmt.Errorf("bivvy %s: %w\n%s", strings.Join(args, " "), err, errs.String())
	}
	return out.String(), cmd.ProcessState.ExitCode(), err
}

func (p *project) run(args ...string) string {
	p.t.Helper()
	out, _, err := p.try(args...)
	if err != nil {
		p.t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

func (p *project) sh(script string) string {
	p.t.Helper()
	return p.run("exec", "--", "sh", "-c", script)
}

func (p *project) state() string {
	p.t.Helper()
	var rows []struct{ State string }
	if err := json.Unmarshal([]byte(p.run("status", "--json")), &rows); err != nil {
		p.t.Fatal(err)
	}
	return rows[0].State
}

func eq(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got %q, want %q", what, got, want)
	}
}

func eventually(t *testing.T, what string, timeout time.Duration, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(timeout); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Errorf("timed out: %s", what)
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestUse(t *testing.T) {
	t.Parallel()
	port := freePort(t)
	p := newProject(t, fmt.Sprintf(`
name: e2e-use
vms:
  main:
    ports: ["%d:8000"]
    mounts: [".:/work", ".:/ro:ro"]
    cloud_init: extra.yaml
    provision:
      - inline: echo root-$(id -un) >>/var/tmp/log
      - path: user.sh
        privileged: false
`, port), map[string]string{
		"extra.yaml": "#cloud-config\nusers: [{name: extra}]\nwrite_files: [{path: /etc/extra, content: yes-extra}]\n",
		"user.sh":    "echo user-$(id -un) | sudo tee -a /var/tmp/log\n",
		"hello":      "from host",
	})
	p.run("up")

	const once = "root-root\nuser-bivvy"
	eq(t, "provisioning", p.sh("cat /var/tmp/log"), once)
	p.run("up")
	eq(t, "a second up", p.sh("cat /var/tmp/log"), once)
	p.run("provision")
	eq(t, "provision", p.sh("cat /var/tmp/log"), once+"\n"+once)
	eq(t, "extra cloud-init", p.sh("cat /etc/extra; id -un extra"), "yes-extraextra")

	if _, code, _ := p.try("exec", "--", "sh", "-c", "exit 7"); code != 7 {
		t.Errorf("exit status %d, want 7", code)
	}
	eq(t, "arguments", p.run("exec", "main", "--", "printf", "%s|", "a b", "$HOME", "it's"), "a b|$HOME|it's|")

	eq(t, "https", p.sh("curl -sS -o /dev/null -w '%{http_code}' https://example.com"), "200")
	eq(t, "disk size", p.sh("[ $(df --output=size -BG / | tail -1 | tr -dc 0-9) -ge 17 ] && echo big"), "big")

	t.Run("published port", func(t *testing.T) {
		p.sh("cd /work && sudo systemd-run --quiet --working-directory=/work python3 -m http.server 8000")
		eventually(t, "http from the host", 15*time.Second, func() bool {
			resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/hello", port))
			if err != nil {
				return false
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			return string(b) == "from host"
		})
	})

	t.Run("host loopback is unreachable", func(t *testing.T) {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		hit := make(chan struct{}, 1)
		go func() {
			if c, err := l.Accept(); err == nil {
				_ = c.Close()
				hit <- struct{}{}
			}
		}()
		p.sh(fmt.Sprintf(`for ip in $(ip route | awk '/default/ {print $3}') 169.254.1.1; do
			timeout 2 bash -c "echo >/dev/tcp/$ip/%d" 2>/dev/null; done; true`, l.Addr().(*net.TCPAddr).Port))
		select {
		case <-hit:
			t.Error("the guest reached a service on the host's loopback")
		case <-time.After(200 * time.Millisecond):
		}
	})

	checkMounts := func(t *testing.T) {
		t.Helper()
		eq(t, "read", p.sh("cat /work/hello"), "from host")
		eq(t, "owner in the guest", p.sh("stat -c %U:%G /work/hello"), "bivvy:bivvy")
		p.sh("rm -f /work/u /work/r; echo u >/work/u; sudo sh -c 'echo r >/work/r'; echo more >>/work/r")
		for _, f := range []string{"u", "r"} {
			st, err := os.Stat(filepath.Join(p.dir, f))
			if err != nil {
				t.Fatal(err)
			}
			if uid := st.Sys().(*syscall.Stat_t).Uid; int(uid) != os.Getuid() {
				t.Errorf("%s belongs to uid %d", f, uid)
			}
		}
		if _, _, err := p.try("exec", "--", "sudo", "touch", "/ro/x"); err == nil {
			t.Error("a read-only mount is writable")
		}
	}
	t.Run("mounts", checkMounts)

	t.Run("cp", func(t *testing.T) {
		p.run("cp", "hello", "main:/tmp/it's here")
		p.run("cp", ":/tmp/it's here", "back")
		b, err := os.ReadFile(filepath.Join(p.dir, "back"))
		if err != nil {
			t.Fatal(err)
		}
		eq(t, "round trip", string(b), "from host")
	})

	t.Run("ssh-config", func(t *testing.T) {
		p.write("ssh_config", p.run("ssh-config"))
		out, err := exec.Command("ssh", "-F", filepath.Join(p.dir, "ssh_config"), "bivvy-e2e-use-main", "id", "-un").CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		eq(t, "user", strings.TrimSpace(string(out)), "bivvy")
	})

	t.Run("guest reboot", func(t *testing.T) {
		const bootID = "cat /proc/sys/kernel/random/boot_id"
		before := p.sh(bootID)
		_, _, _ = p.try("exec", "--", "sudo", "reboot")
		eventually(t, "a new boot", 90*time.Second, func() bool {
			out, _, err := p.try("exec", "--", "sh", "-c", bootID+"; mountpoint -q /work")
			return err == nil && strings.TrimSpace(out) != before
		})
		checkMounts(t)
	})

	// SSH is up before the console is.
	eventually(t, "a login prompt in the console log", 60*time.Second, func() bool {
		return strings.Contains(p.run("logs"), "login:")
	})
	t.Run("guest poweroff", func(t *testing.T) {
		_, _, _ = p.try("exec", "--", "sudo", "poweroff")
		eventually(t, "the VM to stop", 60*time.Second, func() bool { return p.state() == "stopped" })
	})
}

func TestSnapshot(t *testing.T) {
	t.Parallel()
	p := newProject(t, "name: e2e-snap\nvms: {main: {cpus: 1}}\n", nil)
	p.run("up")
	p.sh("echo one | sudo tee /var/tmp/f; sync")
	if _, _, err := p.try("snapshot", "create", "early"); err == nil {
		t.Error("took a snapshot of a running VM")
	}
	start := time.Now()
	p.run("stop")
	if took := time.Since(start); took > 45*time.Second {
		t.Errorf("a clean stop took %s", took)
	}
	eq(t, "state", p.state(), "stopped")
	p.run("snapshot", "create", "one")

	port := freePort(t)
	p.write("bivvy.yaml", fmt.Sprintf("name: e2e-snap\nvms: {main: {cpus: 3, mounts: ['.:/new'], address: 127.0.2.1, ports: ['%d:22']}}\n", port))
	p.run("start")
	eq(t, "data after a restart", p.sh("cat /var/tmp/f"), "one")
	eq(t, "changed settings", p.sh("nproc; mountpoint -q /new && echo mounted"), "3\nmounted")
	if out := p.run("ssh-config"); !strings.Contains(out, "HostName 127.0.2.1\n") {
		t.Errorf("SSH did not move to the new address:\n%s", out)
	}
	for host, want := range map[string]bool{"127.0.2.1": true, "127.0.0.1": false} {
		c, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 2*time.Second)
		if err == nil {
			_ = c.Close()
		}
		if (err == nil) != want {
			t.Errorf("published port on %s: %v", host, err)
		}
	}
	p.sh("echo two | sudo tee /var/tmp/f")
	p.run("stop")
	p.run("snapshot", "restore", "one")
	p.run("start")
	eq(t, "restored data", p.sh("cat /var/tmp/f"), "one")
}

// processes returns the PIDs of processes that mention the VM's directories,
// by program name.
func processes(t *testing.T, needles ...string) map[string][]int {
	t.Helper()
	found := map[string][]int{}
	dirs, _ := filepath.Glob("/proc/[0-9]*")
	for _, d := range dirs {
		b, _ := os.ReadFile(filepath.Join(d, "cmdline"))
		line := strings.ReplaceAll(string(b), "\x00", " ")
		for _, n := range needles {
			if strings.Contains(line, n) {
				pid, _ := strconv.Atoi(filepath.Base(d))
				name, _, _ := strings.Cut(line, " ")
				name = filepath.Base(name)
				found[name] = append(found[name], pid)
				break
			}
		}
	}
	return found
}

func TestCrash(t *testing.T) {
	t.Parallel()
	p := newProject(t, "name: e2e-crash\nvms: {main: {memory: 1G, mounts: ['.:/work']}}\n", nil)
	p.run("create")
	// The VM's run directory is the one that appears with it.
	var needles []string
	find := func() map[string][]int { return processes(t, needles...) }
	for _, victim := range []string{"cloud-hypervisor-v55.0", "passt", "bivvy"} {
		p.run("start")
		vmm := processes(t, "e2e-crash-main/disk.qcow2")["cloud-hypervisor-v55.0"]
		if len(vmm) != 1 {
			t.Fatalf("found VMMs %v", vmm)
		}
		b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", vmm[0]))
		_, rest, _ := strings.Cut(string(b), "path=")
		sock, _, _ := strings.Cut(rest, "\x00")
		needles = []string{filepath.Dir(sock) + "/", "__supervise e2e-crash-main"}

		pids := find()
		name := victim
		for n := range pids { // passt re-executes itself as passt.avx2
			if strings.HasPrefix(n, victim) {
				name = n
			}
		}
		if len(pids[name]) == 0 {
			t.Fatalf("no %s among %v", victim, pids)
		}
		for _, pid := range pids[name] {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		eventually(t, "stopped after killing "+victim, 15*time.Second, func() bool { return p.state() == "stopped" })
		p.run("stop") // cleans up what the supervisor could not
		eventually(t, "no processes after killing "+victim, 5*time.Second, func() bool { return len(find()) == 0 })
	}
	p.run("destroy", "-f")
	eq(t, "state", p.state(), "not created")
}

func TestImages(t *testing.T) {
	t.Parallel()
	for _, ref := range []string{
		"ubuntu:24.04", "debian:13", "fedora:44", "almalinux:10", "rocky:10", "centos:stream10", "arch:latest",
	} {
		t.Run(ref, func(t *testing.T) {
			t.Parallel()
			name := "e2e-" + strings.NewReplacer(":", "-", ".", "-").Replace(ref)
			p := newProject(t, fmt.Sprintf("name: %s\nvms: {main: {image: '%s', mounts: ['.:/work']}}\n", name, ref), nil)
			p.run("up")
			eq(t, "https", p.sh("curl -sS -o /dev/null -w '%{http_code}' https://example.com || python3 -c 'import urllib.request as u; print(u.urlopen(\"https://example.com\").status)'"), "200")
			p.sh("echo hi >/work/f")
			if b, _ := os.ReadFile(filepath.Join(p.dir, "f")); string(b) != "hi\n" {
				t.Errorf("mount: got %q", b)
			}
			p.run("stop")
		})
	}
}

// example runs a copy of a project from examples/, at an address of its own so
// that it does not clash with one that the user is running.
func example(t *testing.T, name, address, testAddress string) *project {
	t.Helper()
	p := &project{t, filepath.Join(t.TempDir(), name)}
	src := filepath.Join(filepath.Dir(filepath.Dir(os.Getenv("BIVVY_BIN"))), "examples", name)
	if err := os.CopyFS(p.dir, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"bivvy.yaml", "config/settings.py"} {
		b, err := os.ReadFile(filepath.Join(p.dir, f))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		p.write(f, strings.ReplaceAll(string(b), address, testAddress))
	}
	t.Cleanup(func() { _, _, _ = p.try("destroy", "-f") })
	p.run("up")
	return p
}

// fetch returns the page once the application answers.
func fetch(t *testing.T, client *http.Client, url string) string {
	t.Helper()
	var body string
	eventually(t, "GET "+url, 60*time.Second, func() bool {
		resp, err := client.Get(url)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		body = string(b)
		return err == nil && resp.StatusCode == http.StatusOK
	})
	return body
}

func contains(t *testing.T, what, text, want string) {
	t.Helper()
	if !strings.Contains(text, want) {
		t.Errorf("%s: missing %q in:\n%s", what, want, text)
	}
}

func TestExamples(t *testing.T) {
	t.Parallel()
	client := &http.Client{Timeout: 10 * time.Second}

	t.Run("docker-compose", func(t *testing.T) {
		t.Parallel()
		p := example(t, "docker-compose", "127.0.10.1", "127.0.110.1")
		const url = "http://127.0.110.1:8080/"
		contains(t, "first view", fetch(t, client, url), "viewed 1 times")
		p.run("provision")
		contains(t, "after provisioning again", fetch(t, client, url), "viewed 2 times")
		p.run("restart")
		contains(t, "after a restart", fetch(t, client, url), "viewed 3 times")

		b, err := os.ReadFile(filepath.Join(p.dir, "web/app.py"))
		if err != nil {
			t.Fatal(err)
		}
		p.write("web/app.py", strings.Replace(string(b), "This page", "This edited page", 1))
		eventually(t, "an edit to take effect", 30*time.Second, func() bool {
			return strings.Contains(fetch(t, client, url), "This edited page")
		})
	})

	t.Run("django", func(t *testing.T) {
		t.Parallel()
		p := example(t, "django", "127.0.11.1", "127.0.111.1")
		const site = "http://127.0.111.1:8000/"
		jar, err := cookiejar.New(nil) // for the CSRF cookie
		if err != nil {
			t.Fatal(err)
		}
		client := &http.Client{Timeout: client.Timeout, Jar: jar}
		page := fetch(t, client, site)
		token := regexp.MustCompile(`name="csrfmiddlewaretoken" value="(\w+)"`).FindStringSubmatch(page)
		if token == nil {
			t.Fatalf("no form in:\n%s", page)
		}
		resp, err := client.PostForm(site, url.Values{"csrfmiddlewaretoken": {token[1]}, "text": {"counted by the worker"}})
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("submitting the form: %s", resp.Status)
		}
		const done = "4 words counted in total"
		eventually(t, "the worker to finish the job", 30*time.Second, func() bool {
			return strings.Contains(fetch(t, client, site), done)
		})
		p.run("provision")
		contains(t, "after provisioning again", fetch(t, client, site), done)
		p.run("restart")
		contains(t, "after a restart", fetch(t, client, site), done)
		eq(t, "services", p.sh("systemctl is-active web worker"), "active\nactive")
		contains(t, "Python", p.sh("readlink -f /home/bivvy/.venv/bin/python"), "/uv/python/")
		p.run("exec", "--", "task", "--dir", "/workspace", "test")
	})

	t.Run("go-files", func(t *testing.T) {
		t.Parallel()
		p := example(t, "go-files", "127.0.12.1", "127.0.112.1")
		const site = "http://127.0.112.1:8080"
		check := func() {
			t.Helper()
			contains(t, "listing", fetch(t, client, site+"/"), `href="/notes"`)
			contains(t, "view", fetch(t, client, site+"/notes/mountains.csv"), "Ben Nevis,1345")
			contains(t, "download", fetch(t, client, site+"/page.html?download"), "<h1>Hello</h1>")
		}
		check()
		resp, err := client.Get(site + "/..%2f..%2fetc%2fpasswd")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("a path out of the directory: %s", resp.Status)
		}
		p.run("exec", "--", "task", "--dir", "/workspace", "test")
		p.run("provision")
		check()
		p.run("restart")
		check()
	})
}

func TestDomains(t *testing.T) {
	t.Parallel()
	hosts := func() string {
		t.Helper()
		for _, e := range env {
			if path, ok := strings.CutPrefix(e, "BIVVY_HOSTS_FILE="); ok {
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
		}
		return ""
	}
	const yaml = "name: e2e-names\nvms: {main: {cpus: 1, address: 127.0.120.1, domains: [%s], ports: ['80:8000']}}\n"
	p := newProject(t, fmt.Sprintf(yaml, "mine.test"), nil)
	if _, _, err := p.try("up"); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("took a name from the user's own line: %v", err)
	}
	eq(t, "hosts file after a conflict", hosts(), hostsFile)

	p.write("bivvy.yaml", fmt.Sprintf(yaml, "api.names.test, names.test"))
	const line = "127.0.120.1 api.names.test names.test # bivvy: e2e-names-main\n"
	contains(t, "lines to add by hand", p.run("hosts", "--print")+"\n", line)
	p.run("up")
	eq(t, "hosts file", hosts(), hostsFile+line)
	// The host decides whether port 80 is allowed.
	hostPort, url := "8080", "http://api.names.test:8080"
	if b, err := os.ReadFile("/proc/sys/net/ipv4/ip_unprivileged_port_start"); err != nil {
		t.Fatal(err)
	} else if n, _ := strconv.Atoi(strings.TrimSpace(string(b))); n <= 80 {
		hostPort, url = "80", "http://api.names.test"
	}
	contains(t, "status", p.run("status")+"\n", url+"\n")
	p.sh("sudo systemd-run --quiet python3 -m http.server 8000")
	fetch(t, &http.Client{Timeout: 10 * time.Second}, "http://127.0.120.1:"+hostPort)

	p.write("bivvy.yaml", fmt.Sprintf(yaml, "new.names.test"))
	p.run("up")
	eq(t, "names of a running VM", hosts(), hostsFile+line)
	p.run("restart")
	const newLine = "127.0.120.1 new.names.test # bivvy: e2e-names-main\n"
	eq(t, "changed name", hosts(), hostsFile+newLine)
	p.run("stop")
	eq(t, "after a stop", hosts(), hostsFile+newLine)
	p.run("destroy", "-f")
	eq(t, "after destroying the VM", hosts(), hostsFile)

	// The name would be a conflict if bivvy had to manage it.
	p.write("bivvy.yaml", "defaults: {manage_hosts: false}\n"+fmt.Sprintf(yaml, "mine.test"))
	p.run("up")
	contains(t, "status without managed names", p.run("status")+"\n", strings.Replace(url, "api.names.test", "mine.test", 1)+"\n")
	p.run("restart")
	eq(t, "after starting a VM without managed names", hosts(), hostsFile)
	p.run("destroy", "-f")
	eq(t, "after destroying a VM without managed names", hosts(), hostsFile)
}
