package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"go.virtualstaticvoid.com/bivvy/internal/config"
	"go.virtualstaticvoid.com/bivvy/internal/vm"
)

func table(out io.Writer, rows [][]string) error {
	w := tabwriter.NewWriter(out, 0, 0, 3, ' ', 0)
	for _, r := range rows {
		fmt.Fprintln(w, strings.Join(r, "\t"))
	}
	return w.Flush()
}

func writeJSON(out io.Writer, v any) error {
	e := json.NewEncoder(out)
	e.SetIndent("", "  ")
	return e.Encode(v)
}

// row is the public view of a VM; its JSON form is meant for scripts.
type row struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Project string    `json:"project,omitempty"`
	State   string    `json:"state"`
	Image   string    `json:"image"`
	CPUs    int       `json:"cpus,omitempty"`
	Memory  uint64    `json:"memory,omitempty"`
	Disk    uint64    `json:"disk,omitempty"`
	Address string    `json:"address,omitempty"`
	Domains []string  `json:"domains,omitempty"`
	URLs    []string  `json:"urls,omitempty"`
	SSHPort int       `json:"ssh_port,omitempty"`
	Ports   []string  `json:"ports"`
	Mounts  []string  `json:"mounts"`
	Created time.Time `json:"created,omitzero"`
}

func urls(v *vm.VM) []string {
	var out []string
	for _, p := range v.Ports() {
		if p.Proto != "tcp" || p.Bind != v.Spec.Address && p.Bind != "0.0.0.0" {
			continue
		}
		for _, d := range v.Spec.Domains {
			out = append(out, urlFor(d, p))
		}
	}
	return out
}

// urlFor guesses from the port numbers whether a port speaks HTTP.
func urlFor(domain string, p config.Port) string {
	is := func(ports ...int) bool { return slices.Contains(ports, p.Host) || slices.Contains(ports, p.Guest) }
	at := fmt.Sprintf("%s:%d", domain, p.Host)
	switch {
	case p.Host == 80:
		return "http://" + domain
	case p.Host == 443:
		return "https://" + domain
	case is(443, 8443):
		return "https://" + at
	case is(80, 3000, 5000, 8000, 8080):
		return "http://" + at
	}
	return at
}

func describe(v *vm.VM) row {
	r := row{
		ID: v.ID, Name: v.Name, Project: v.Project, State: v.State(), Image: v.Spec.Image,
		CPUs: v.Spec.CPUs, Memory: v.Spec.Memory, Disk: v.Spec.Disk, Address: v.Spec.Address, Domains: v.Spec.Domains, URLs: urls(v), SSHPort: v.SSHPort,
		Ports: []string{}, Mounts: []string{}, Created: v.Created,
	}
	for _, p := range v.Ports() {
		r.Ports = append(r.Ports, p.String())
	}
	for _, m := range v.Spec.Mounts {
		s := m.Host + ":" + m.Guest
		if m.ReadOnly {
			s += ":ro"
		}
		r.Mounts = append(r.Mounts, s)
	}
	return r
}

func listCmd() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use: "list", Aliases: []string{"ls"}, Short: "List all VMs", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			all, err := vm.List()
			if err != nil {
				return err
			}
			rows := []row{}
			for _, v := range all {
				rows = append(rows, describe(v))
			}
			if asJSON {
				return writeJSON(c.OutOrStdout(), rows)
			}
			lines := [][]string{{"ID", "STATE", "IMAGE", "PORTS", "PROJECT"}}
			for _, r := range rows {
				lines = append(lines, []string{r.ID, r.State, r.Image, strings.Join(r.Ports, ", "), r.Project})
			}
			return table(c.OutOrStdout(), lines)
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return c
}

func statusCmd() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use: "status [vm...]", Short: "Show the state of VMs in detail", ValidArgsFunction: completeVMs,
		RunE: func(c *cobra.Command, args []string) error {
			ts, err := targets(args)
			if err != nil {
				return err
			}
			rows := []row{}
			for _, t := range ts {
				v, err := t.load()
				switch {
				case err == nil:
					rows = append(rows, describe(v))
				case errors.Is(err, vm.ErrNotFound) && t.def != nil:
					rows = append(rows, row{
						ID: t.id, Name: t.def.Name, Project: t.def.Project, State: "not created",
						Image: t.def.Spec.Image, Ports: []string{}, Mounts: []string{},
					})
				default:
					return err
				}
			}
			if asJSON {
				return writeJSON(c.OutOrStdout(), rows)
			}
			for i, r := range rows {
				if i > 0 {
					fmt.Fprintln(c.OutOrStdout())
				}
				lines := [][]string{{"ID:", r.ID}, {"State:", r.State}, {"Image:", r.Image}}
				if r.CPUs > 0 {
					lines = append(lines,
						[]string{"Resources:", fmt.Sprintf("%d CPUs, %d MiB memory, %d GiB disk", r.CPUs, r.Memory>>20, r.Disk>>30)},
						[]string{"SSH:", fmt.Sprintf("%s:%d", r.Address, r.SSHPort)})
				}
				for _, u := range r.URLs {
					lines = append(lines, []string{"URL:", u})
				}
				for _, p := range r.Ports {
					lines = append(lines, []string{"Port:", p})
				}
				for _, m := range r.Mounts {
					lines = append(lines, []string{"Mount:", m})
				}
				if err := table(c.OutOrStdout(), lines); err != nil {
					return err
				}
			}
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return c
}
