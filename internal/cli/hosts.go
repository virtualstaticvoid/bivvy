package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"go.virtualstaticvoid.com/bivvy/internal/config"
	"go.virtualstaticvoid.com/bivvy/internal/hosts"
	"go.virtualstaticvoid.com/bivvy/internal/vm"
)

const (
	systemHosts = "/etc/hosts"
	// editHostsCommand is the hidden command that bivvy runs as root.
	editHostsCommand = "__hosts"
)

// hostsFile can be redirected, which the end-to-end tests do.
func hostsFile() string {
	if p := os.Getenv("BIVVY_HOSTS_FILE"); p != "" {
		return p
	}
	return systemHosts
}

func hostsEntry(id string, s config.Spec) hosts.Entry {
	if s.UnmanagedHosts {
		return hosts.Entry{ID: id}
	}
	return hosts.Entry{ID: id, Address: s.Address, Names: s.Domains}
}

// A line from before the setting changed stays until the user runs "bivvy hosts".
func leaveHosts(id string, s config.Spec, log io.Writer) bool {
	if !s.UnmanagedHosts {
		return false
	}
	path := hostsFile()
	if b, err := os.ReadFile(path); err == nil && slices.Contains(hosts.Managed(string(b)), id) {
		fmt.Fprintf(log, "%s still has a line in %s; run \"bivvy hosts\" to remove it\n", id, path)
	}
	return true
}

func nameTargets(ctx context.Context, ts []target, log io.Writer) error {
	var entries []hosts.Entry
	for _, t := range ts {
		var spec config.Spec
		v, err := t.load()
		switch {
		case err == nil && (t.def == nil || v.Running()): // changes wait for a restart
			spec = v.Spec
		case t.def != nil && (err == nil || errors.Is(err, vm.ErrNotFound)):
			spec = t.def.Spec
		default:
			return err
		}
		if !leaveHosts(t.id, spec, log) {
			entries = append(entries, hostsEntry(t.id, spec))
		}
	}
	_, err := editHosts(ctx, entries, log)
	return err
}

// editHosts reports whether the file is up to date. It only returns an error if
// the change makes no sense: VMs are usable without their names.
func editHosts(ctx context.Context, entries []hosts.Entry, log io.Writer) (done bool, err error) {
	path := hostsFile()
	b, err := os.ReadFile(path)
	if err != nil {
		if !slices.ContainsFunc(entries, func(e hosts.Entry) bool { return len(e.Names) > 0 }) {
			return true, nil
		}
		return false, err
	}
	text, err := hosts.Apply(string(b), entries)
	if err != nil {
		return false, err
	}
	if text == string(b) {
		return true, nil
	}

	err = hosts.Update(path, entries)
	if errors.Is(err, os.ErrPermission) && path == systemHosts {
		fmt.Fprintf(log, "Updating the domains in %s (needs sudo)\n", path)
		err = sudoEditHosts(ctx, entries)
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		fmt.Fprintf(log, "Warning: could not update %s: %v\nRun \"bivvy hosts\" to try again, or change it yourself:\n", path, err)
		for _, l := range changedLines(string(b), text) {
			fmt.Fprintln(log, "  "+l)
		}
	}
	return err == nil, nil
}

func sudoEditHosts(ctx context.Context, entries []hosts.Entry) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	var args []string
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		args = append(args, "-n") // fail rather than ask
	}
	args = append(args, "--", self, editHostsCommand)
	for _, e := range entries {
		args = append(args, formatEntry(e))
	}
	cmd := exec.CommandContext(ctx, "sudo", args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stderr, os.Stderr
	return cmd.Run()
}

func changedLines(a, b string) []string {
	var out []string
	from, to := strings.Split(a, "\n"), strings.Split(b, "\n")
	for _, l := range from {
		if !slices.Contains(to, l) {
			out = append(out, "- "+l)
		}
	}
	for _, l := range to {
		if !slices.Contains(from, l) {
			out = append(out, "+ "+l)
		}
	}
	return out
}

// Entries are passed to the privileged command as "id=address,name,name", or
// "id=" to remove one.
func formatEntry(e hosts.Entry) string {
	if len(e.Names) == 0 {
		return e.ID + "="
	}
	return e.ID + "=" + strings.Join(append([]string{e.Address}, e.Names...), ",")
}

func parseEntry(s string) (hosts.Entry, error) {
	id, rest, ok := strings.Cut(s, "=")
	e := hosts.Entry{ID: id}
	if !ok {
		return e, fmt.Errorf("invalid entry %q", s)
	}
	if rest != "" {
		f := strings.Split(rest, ",")
		if e.Address, e.Names = f[0], f[1:]; len(e.Names) == 0 {
			return e, fmt.Errorf("invalid entry %q", s)
		}
	}
	return e, e.Check()
}

func editHostsCmd() *cobra.Command {
	return &cobra.Command{
		Use: editHostsCommand, Hidden: true, Args: cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			var entries []hosts.Entry
			for _, a := range args {
				e, err := parseEntry(a)
				if err != nil {
					return err
				}
				entries = append(entries, e)
			}
			return hosts.Update(systemHosts, entries)
		},
	}
}

func hostsCmd() *cobra.Command {
	var show bool
	c := &cobra.Command{
		Use: "hosts", Short: "Bring the domains in /etc/hosts up to date", Args: cobra.NoArgs,
		Long: `Add the domains of all VMs, including those that the project file defines, to
/etc/hosts, and remove those of VMs that are gone or have "manage_hosts: false". "up", "start" and "destroy" do
this for the VMs they work on. It asks for your password only if the file changes.`,
		RunE: func(c *cobra.Command, _ []string) error {
			entries, err := allEntries()
			if err != nil {
				return err
			}
			if show {
				for _, e := range entries {
					if len(e.Names) > 0 {
						fmt.Fprintln(c.OutOrStdout(), e)
					}
				}
				return nil
			}
			b, err := os.ReadFile(hostsFile())
			if err != nil {
				return err
			}
			for _, id := range hosts.Managed(string(b)) {
				known := slices.ContainsFunc(entries, func(e hosts.Entry) bool { return e.ID == id })
				if !known && config.CheckID(id) == nil {
					entries = append(entries, hosts.Entry{ID: id})
				}
			}
			done, err := editHosts(c.Context(), entries, c.ErrOrStderr())
			if err == nil && !done {
				return exitCode(1) // the reason has been printed
			}
			return err
		},
	}
	c.Flags().BoolVar(&show, "print", false, "print the lines instead of changing the file")
	return c
}

// The project file decides for its own VMs, unless they are running with other
// settings.
func allEntries() ([]hosts.Entry, error) {
	all, err := vm.List()
	if err != nil {
		return nil, err
	}
	ts, err := targets(nil)
	if err != nil && !errors.Is(err, config.ErrNoProject) {
		return nil, err
	}
	var entries []hosts.Entry
	for _, v := range all {
		spec := v.Spec
		for _, t := range ts {
			if t.id == v.ID && t.def != nil && !v.Running() {
				spec = t.def.Spec
			}
		}
		entries = append(entries, hostsEntry(v.ID, spec))
	}
	for _, t := range ts {
		if t.def != nil && !slices.ContainsFunc(all, func(v *vm.VM) bool { return v.ID == t.id }) {
			entries = append(entries, hostsEntry(t.id, t.def.Spec))
		}
	}
	return entries, nil
}
