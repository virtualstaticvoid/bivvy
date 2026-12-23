package config

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type Spec struct {
	Image   string   `json:"image"`
	CPUs    int      `json:"cpus"`
	Memory  uint64   `json:"memory"` // bytes
	Disk    uint64   `json:"disk"`   // bytes
	User    string   `json:"user"`
	Address string   `json:"address"`           // host loopback address for SSH and published ports
	Domains []string `json:"domains,omitempty"` // host names for Address
	// The opposite of manage_hosts, so that a vm.json without it means managed.
	UnmanagedHosts bool          `json:"unmanaged_hosts,omitempty"`
	Ports          []Port        `json:"ports,omitempty"`
	Mounts         []Mount       `json:"mounts,omitempty"`
	Provision      []Provisioner `json:"provision,omitempty"`
	CloudInit      string        `json:"cloud_init,omitempty"` // absolute path
}

type Port struct {
	Bind  string `json:"bind"`
	Host  int    `json:"host"`
	Guest int    `json:"guest"`
	Proto string `json:"proto"` // "tcp" or "udp"
}

func (p Port) String() string {
	bind := p.Bind
	if strings.Contains(bind, ":") {
		bind = "[" + bind + "]"
	}
	return fmt.Sprintf("%s:%d->%d/%s", bind, p.Host, p.Guest, p.Proto)
}

type Mount struct {
	Host     string `json:"host"` // absolute path
	Guest    string `json:"guest"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

// Provisioner is a script to run in the guest: exactly one field of Inline and
// Path is set.
type Provisioner struct {
	Inline     string `json:"inline,omitempty"`
	Path       string `json:"path,omitempty"` // absolute path
	Privileged bool   `json:"privileged"`
}

func (p Provisioner) String() string {
	if p.Path != "" {
		return p.Path
	}
	line, _, more := strings.Cut(strings.TrimSpace(p.Inline), "\n")
	if more {
		line += " ..."
	}
	return line
}

var (
	nameRE   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	domainRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
	userRE   = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	sizeRE   = regexp.MustCompile(`^(\d+)\s*([KMGT])(i?B)?$`)
)

// CheckName validates a project or VM name, which must also be a hostname.
func CheckName(kind, name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf("invalid %s name %q: use lowercase letters, digits and hyphens (at most 63)", kind, name)
	}
	return nil
}

// CheckAddress validates the address of a VM. SSH listens on it, so it must not
// be reachable from elsewhere.
func CheckAddress(s string) error {
	if a, err := netip.ParseAddr(s); err != nil || !a.Is4() || !a.IsLoopback() {
		return fmt.Errorf("invalid address %q: use a loopback address such as 127.0.2.1; to publish a port elsewhere, give the port its own bind address", s)
	}
	return nil
}

// CheckDomain validates a name for the hosts file, in lower case.
func CheckDomain(s string) error {
	switch {
	case strings.Contains(s, "*"):
		return fmt.Errorf("invalid domain %q: the hosts file has no wildcards, so list every name", s)
	case s == "localhost" || strings.HasSuffix(s, ".localhost"):
		return fmt.Errorf("invalid domain %q: browsers always take it for 127.0.0.1; use another ending, such as .local or .test", s)
	case len(s) > 253 || !domainRE.MatchString(s) || !strings.ContainsAny(s, "abcdefghijklmnopqrstuvwxyz"):
		return fmt.Errorf("invalid domain %q: use letters, digits, hyphens and dots, such as api.myapp.local", s)
	}
	return nil
}

// ParseSize parses sizes such as "512M" and "20G", in powers of 1024.
func ParseSize(s string) (uint64, error) {
	m := sizeRE.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, fmt.Errorf("invalid size %q: use a number with a unit, such as 512M or 20G", s)
	}
	n, err := strconv.ParseUint(m[1], 10, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid size %q: too large", s)
	}
	return n << (10 * (1 + strings.Index("KMGT", m[2]))), nil
}

// ParsePort parses "[bind:]host:guest[/tcp|/udp]". The port is bound to address
// unless it names another one.
func ParsePort(s, address string) (Port, error) {
	fail := func(why string) (Port, error) {
		return Port{}, fmt.Errorf("invalid port %q: %s (expected [bind:]host:guest[/udp])", s, why)
	}
	rest, proto, ok := strings.Cut(s, "/")
	if !ok {
		proto = "tcp"
	}
	if proto != "tcp" && proto != "udp" {
		return fail("unknown protocol " + strconv.Quote(proto))
	}
	i := strings.LastIndex(rest, ":")
	if i < 0 {
		return fail("missing guest port")
	}
	guest, err := portNumber(rest[i+1:])
	if err != nil {
		return fail(err.Error())
	}
	bind, hostPort := address, rest[:i]
	if j := strings.LastIndex(hostPort, ":"); j >= 0 {
		bind, hostPort = strings.Trim(hostPort[:j], "[]"), hostPort[j+1:]
		addr, err := netip.ParseAddr(bind)
		if err != nil {
			return fail("the bind address must be an IP address")
		}
		bind = addr.String()
	}
	host, err := portNumber(hostPort)
	if err != nil {
		return fail(err.Error())
	}
	return Port{Bind: bind, Host: host, Guest: guest, Proto: proto}, nil
}

func portNumber(s string) (int, error) {
	n, err := strconv.ParseUint(s, 10, 16)
	if err != nil || n == 0 {
		return 0, fmt.Errorf("%q is not a port number", s)
	}
	return int(n), nil
}

// ParseMount parses "host:guest[:ro|:rw]". A relative host path is taken from dir.
func ParseMount(s, dir string) (Mount, error) {
	fail := func(why string) (Mount, error) {
		return Mount{}, fmt.Errorf("invalid mount %q: %s (expected host:guest[:ro])", s, why)
	}
	var m Mount
	parts := strings.Split(s, ":")
	if len(parts) == 3 {
		switch parts[2] {
		case "ro":
			m.ReadOnly = true
		case "rw":
		default:
			return fail("unknown option " + strconv.Quote(parts[2]))
		}
		parts = parts[:2]
	}
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return fail("needs a host and a guest path")
	}
	m.Host = resolve(parts[0], dir)
	m.Guest = filepath.Clean(parts[1])
	if !filepath.IsAbs(m.Guest) || m.Guest == "/" {
		return fail("the guest path must be absolute and not /")
	}
	if strings.ContainsAny(m.Guest, " \t\n\\\"'#$`") {
		return fail("the guest path cannot contain spaces, quotes or shell characters")
	}
	st, err := os.Stat(m.Host)
	if err != nil {
		return fail(err.Error())
	}
	if !st.IsDir() {
		return fail(m.Host + " is not a directory")
	}
	return m, nil
}

func resolve(path, dir string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[1:])
		}
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	return filepath.Clean(path)
}

var idRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// CheckID validates the ID of a VM, which is either a VM name or a project and
// a VM name joined by a hyphen.
func CheckID(id string) error {
	if !idRE.MatchString(id) {
		return fmt.Errorf("invalid VM name %q", id)
	}
	return nil
}
