// Package config reads and validates bivvy.yaml.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/goccy/go-yaml"
)

const FileName = "bivvy.yaml"

var ErrNoProject = errors.New("no " + FileName + " found in this directory or its parents")

const (
	defaultImage   = "ubuntu:26.04"
	defaultCPUs    = 2
	defaultMemory  = "2G"
	defaultDisk    = "20G"
	defaultUser    = "bivvy"
	DefaultAddress = "127.0.0.1"
	minMemory      = 256 << 20
)

// VM is a VM definition as written by the user. Unset fields are inherited
// from the project's defaults and then from the built-in ones.
type VM struct {
	Image       string      `yaml:"image"`
	CPUs        int         `yaml:"cpus"`
	Memory      string      `yaml:"memory"`
	Disk        string      `yaml:"disk"`
	User        string      `yaml:"user"`
	Address     string      `yaml:"address"`
	Domains     []string    `yaml:"domains"`
	ManageHosts *bool       `yaml:"manage_hosts"`
	Ports       []string    `yaml:"ports"`
	Mounts      []string    `yaml:"mounts"`
	Provision   []Provision `yaml:"provision"`
	CloudInit   string      `yaml:"cloud_init"`
}

type Provision struct {
	Inline     string `yaml:"inline"`
	Path       string `yaml:"path"`
	Privileged *bool  `yaml:"privileged"`
}

type file struct {
	Name     string         `yaml:"name"`
	Defaults VM             `yaml:"defaults"`
	VMs      map[string]*VM `yaml:"vms"`
}

type Project struct {
	Name string
	Dir  string
	VMs  map[string]Spec
}

func (p *Project) Names() []string {
	names := make([]string, 0, len(p.VMs))
	for n := range p.VMs {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func Find(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for {
		path := filepath.Join(dir, FileName)
		if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() {
			return path, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", ErrNoProject
		}
		dir = parent
	}
}

func Load(path string) (*Project, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f file
	if len(strings.TrimSpace(string(b))) > 0 {
		if err := yaml.UnmarshalWithOptions(b, &f, yaml.Strict()); err != nil {
			return nil, fmt.Errorf("%s:\n%s", path, yaml.FormatError(err, false, true))
		}
	}

	p := &Project{Name: f.Name, Dir: filepath.Dir(path), VMs: map[string]Spec{}}
	if p.Name == "" {
		p.Name = nameFromDir(p.Dir)
	}
	if err := CheckName("project", p.Name); err != nil {
		return nil, fmt.Errorf("%s: %w; set \"name\"", path, err)
	}
	if len(f.VMs) == 0 {
		f.VMs = map[string]*VM{"default": nil}
	}
	var errs []error
	if len(f.Defaults.Domains) > 0 {
		errs = append(errs, errors.New("defaults: a domain belongs to one VM: set \"domains\" there"))
	}
	for name, vm := range f.VMs {
		if vm == nil {
			vm = &VM{}
		}
		if err := CheckName("VM", name); err != nil {
			errs = append(errs, err)
			continue
		}
		spec, err := vm.inherit(f.Defaults).Resolve(p.Dir)
		if err != nil {
			errs = append(errs, fmt.Errorf("vm %q: %w", name, err))
			continue
		}
		p.VMs[name] = spec
	}
	if len(errs) > 0 {
		slices.SortFunc(errs, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
		return nil, fmt.Errorf("%s: %w", path, errors.Join(errs...))
	}
	return p, nil
}

var notName = regexp.MustCompile(`[^a-z0-9]+`)

func nameFromDir(dir string) string {
	return strings.Trim(notName.ReplaceAllString(strings.ToLower(filepath.Base(dir)), "-"), "-")
}

func or[T comparable](v, fallback T) T {
	var zero T
	if v == zero {
		return fallback
	}
	return v
}

func (v VM) inherit(d VM) VM {
	v.Image = or(v.Image, d.Image)
	v.CPUs = or(v.CPUs, d.CPUs)
	v.Memory = or(v.Memory, d.Memory)
	v.Disk = or(v.Disk, d.Disk)
	v.User = or(v.User, d.User)
	v.Address = or(v.Address, d.Address)
	v.CloudInit = or(v.CloudInit, d.CloudInit)
	if v.ManageHosts == nil {
		v.ManageHosts = d.ManageHosts
	}
	// Lists are replaced as a whole; an explicit empty list clears the default.
	if v.Ports == nil {
		v.Ports = d.Ports
	}
	if v.Mounts == nil {
		v.Mounts = d.Mounts
	}
	if v.Provision == nil {
		v.Provision = d.Provision
	}
	return v
}

// Resolve applies the built-in defaults and validates the definition. Relative
// paths are taken from dir.
func (v VM) Resolve(dir string) (Spec, error) {
	v = v.inherit(VM{
		Image: defaultImage, CPUs: defaultCPUs, Memory: defaultMemory,
		Disk: defaultDisk, User: defaultUser, Address: DefaultAddress,
	})
	s := Spec{Image: v.Image, CPUs: v.CPUs, User: v.User, Address: v.Address}
	s.UnmanagedHosts = v.ManageHosts != nil && !*v.ManageHosts
	var errs []error
	check := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}

	var err error
	s.Memory, err = ParseSize(v.Memory)
	check(err)
	if err == nil && (s.Memory < minMemory || s.Memory%(2<<20) != 0) {
		check(fmt.Errorf("memory %s must be at least 256M and a multiple of 2M", v.Memory))
	}
	s.Disk, err = ParseSize(v.Disk)
	check(err)
	if s.CPUs < 1 || s.CPUs > 254 {
		check(fmt.Errorf("cpus must be between 1 and 254, not %d", s.CPUs))
	}
	if !userRE.MatchString(s.User) || s.User == "root" {
		check(fmt.Errorf("invalid user %q: use a non-root Linux user name", s.User))
	}
	check(CheckAddress(s.Address))
	for _, d := range v.Domains {
		d = strings.ToLower(d)
		check(CheckDomain(d))
		if !slices.Contains(s.Domains, d) {
			s.Domains = append(s.Domains, d)
		}
	}
	// Relative image files belong to the project, like every other path.
	if strings.HasPrefix(s.Image, "./") || strings.HasPrefix(s.Image, "../") || strings.HasPrefix(s.Image, "~/") {
		s.Image = resolve(s.Image, dir)
	}

	hostPorts := map[string]bool{}
	for _, text := range v.Ports {
		p, err := ParsePort(text, s.Address)
		check(err)
		key := fmt.Sprintf("%s %s %d", p.Proto, p.Bind, p.Host)
		if err == nil && hostPorts[key] {
			check(fmt.Errorf("host port %d is published twice", p.Host))
		}
		hostPorts[key] = true
		s.Ports = append(s.Ports, p)
	}
	guestPaths := map[string]bool{}
	for _, text := range v.Mounts {
		m, err := ParseMount(text, dir)
		check(err)
		if err == nil && guestPaths[m.Guest] {
			check(fmt.Errorf("%s is mounted twice", m.Guest))
		}
		guestPaths[m.Guest] = true
		s.Mounts = append(s.Mounts, m)
	}
	for i, p := range v.Provision {
		if (p.Inline == "") == (p.Path == "") {
			check(fmt.Errorf("provision step %d needs either \"inline\" or \"path\"", i+1))
			continue
		}
		step := Provisioner{Inline: p.Inline, Privileged: p.Privileged == nil || *p.Privileged}
		if p.Path != "" {
			step.Path = resolve(p.Path, dir)
			check(isFile(step.Path))
		}
		s.Provision = append(s.Provision, step)
	}
	if v.CloudInit != "" {
		s.CloudInit = resolve(v.CloudInit, dir)
		check(isFile(s.CloudInit))
	}
	return s, errors.Join(errs...)
}

func isFile(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("%s is not a file", path)
	}
	return nil
}

const Starter = `# Reference: https://github.com/virtualstaticvoid/bivvy#project-file
defaults:
  image: %s    # "bivvy image list" shows the choices
  cpus: 2
  memory: 2G
  disk: 20G

vms:
  default:
    mounts:
      - .:/workspace
    # address: 127.0.2.1 # for SSH and published ports, instead of 127.0.0.1
    # domains:           # names for the address, kept in /etc/hosts with sudo
    #   - myapp.local
    # manage_hosts: false # leave /etc/hosts alone, and resolve the domains yourself
    # ports:
    #   - 8080:80
    # provision:
    #   - inline: apt-get update && apt-get install -y nginx
`

const DefaultImage = defaultImage
