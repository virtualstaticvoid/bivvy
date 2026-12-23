// Package paths locates bivvy's files on the host.
package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func base(env, fallback string) string {
	dir := os.Getenv(env)
	if !filepath.IsAbs(dir) { // the XDG spec says to ignore relative paths
		home, err := os.UserHomeDir()
		if err != nil {
			home = "/nonexistent"
		}
		dir = filepath.Join(home, fallback)
	}
	return filepath.Join(dir, "bivvy")
}

// Data holds VM state.
func Data() string { return base("XDG_DATA_HOME", ".local/share") }

// Cache holds images and downloaded tools.
func Cache() string { return base("XDG_CACHE_HOME", ".cache") }

// Config holds the user's own image catalogue.
func Config() string { return base("XDG_CONFIG_HOME", ".config") }

// Downloads is the user's file that overrides which VMM and firmware are used.
func Downloads() string { return filepath.Join(Data(), "downloads.json") }

func VMs() string    { return filepath.Join(Data(), "vms") }
func Locks() string  { return filepath.Join(Data(), "locks") }
func Images() string { return filepath.Join(Cache(), "images") }
func Tools() string  { return filepath.Join(Cache(), "tools") }

// Run holds sockets. It lives in the data directory rather than
// $XDG_RUNTIME_DIR because the AppArmor profile shipped with passt only lets
// it create sockets below $HOME and /tmp.
func Run() string { return filepath.Join(Data(), "run") }

// Check rejects locations that cannot be passed to cloud-hypervisor, whose
// options are comma separated.
func Check() error {
	for _, dir := range []string{Data(), Cache()} {
		if strings.ContainsAny(dir, ",[]\"\n") {
			return fmt.Errorf("unsupported character in directory %q: set XDG_DATA_HOME and XDG_CACHE_HOME to paths without commas, quotes or brackets", dir)
		}
	}
	return nil
}
