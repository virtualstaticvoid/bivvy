package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"

	"go.virtualstaticvoid.com/bivvy/internal/paths"
)

// The releases that this version of bivvy is tested with.
var (
	defaultVMM = release{
		Version: "v55.0",
		URL:     "https://github.com/cloud-hypervisor/cloud-hypervisor/releases/download/v55.0/cloud-hypervisor-static",
		SHA256:  "ce7133bf535ed5a4e2a63ea1f26025445a5b1241f73ddfb81ff2fbcb2e803a59",
	}
	defaultFirmware = release{
		Version: "ch-97eeb7b09",
		URL:     "https://github.com/cloud-hypervisor/edk2/releases/download/ch-97eeb7b09/CLOUDHV.fd",
		SHA256:  "dc2fc8f0e43b96712d9fccc52a3a590769606412b3e1bc911d217addd3bef624",
	}
)

type release struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
}

var (
	versionRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`) // becomes part of a file name
	sha256RE  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func (r release) check() error {
	if !versionRE.MatchString(r.Version) {
		return fmt.Errorf("invalid version %q: use letters, digits and . _ + -", r.Version)
	}
	if u, err := url.Parse(r.URL); err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
		return fmt.Errorf("invalid url %q: use an https:// address", r.URL)
	}
	if !sha256RE.MatchString(strings.ToLower(r.SHA256)) {
		return fmt.Errorf("invalid sha256 %q: use 64 hexadecimal digits", r.SHA256)
	}
	return nil
}

func Downloads() (vmm, firmware Download, err error) {
	path := paths.Downloads()
	fail := func(err error) (Download, Download, error) {
		return Download{}, Download{}, fmt.Errorf("%s: %w", path, err)
	}
	var overrides struct {
		VMM      *release `json:"cloud-hypervisor"`
		Firmware *release `json:"firmware"`
	}
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Download{}, Download{}, err
	}
	if len(bytes.TrimSpace(b)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields() // a misspelt name would otherwise do nothing
		if err := dec.Decode(&overrides); err != nil {
			return fail(err)
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
			return fail(errors.New("unexpected text after the closing brace"))
		}
	}
	vmm = Download{Name: "cloud-hypervisor", Mode: 0o755}
	if err := vmm.choose(defaultVMM, overrides.VMM); err != nil {
		return fail(fmt.Errorf("cloud-hypervisor: %w", err))
	}
	firmware = Download{Name: "CLOUDHV.fd", Mode: 0o644}
	if err := firmware.choose(defaultFirmware, overrides.Firmware); err != nil {
		return fail(fmt.Errorf("firmware: %w", err))
	}
	return vmm, firmware, nil
}

func (d *Download) choose(r release, override *release) error {
	if override != nil {
		if err := override.check(); err != nil {
			return err
		}
		r, d.Custom = *override, true
	}
	d.Version, d.URL, d.SHA256 = r.Version, r.URL, strings.ToLower(r.SHA256)
	return nil
}
