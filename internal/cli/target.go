package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"go.virtualstaticvoid.com/bivvy/internal/config"
	"go.virtualstaticvoid.com/bivvy/internal/vm"
)

// loadProject returns the project around the working directory, or nil.
func loadProject() (*config.Project, error) {
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	path, err := config.Find(wd)
	if errors.Is(err, config.ErrNoProject) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return config.Load(path)
}

func definition(p *config.Project, name string) vm.Definition {
	return vm.Definition{ID: p.Name + "-" + name, Name: name, Project: p.Dir, Spec: p.VMs[name]}
}

// target is a VM named on the command line.
type target struct {
	id  string
	def *vm.Definition // nil for a VM that is not defined by the current project
}

// load returns the VM, making sure that it belongs to this project.
func (t target) load() (*vm.VM, error) {
	v, err := vm.Load(t.id)
	if err != nil {
		if errors.Is(err, vm.ErrNotFound) && t.def != nil {
			return nil, fmt.Errorf("%w: run \"bivvy up\" first", err)
		}
		return nil, err
	}
	if t.def != nil && v.Project != t.def.Project {
		owner := v.Project
		if owner == "" {
			owner = "no project"
		}
		return nil, fmt.Errorf("the VM %s already exists and belongs to %s: give this project another \"name\" in %s", t.id, owner, config.FileName)
	}
	return v, nil
}

// targets resolves VM names: first against the project, then against the IDs of
// all VMs. No names means every VM of the project.
func targets(names []string) ([]target, error) {
	p, err := loadProject()
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		if p == nil {
			return nil, fmt.Errorf("%w: name a VM (see \"bivvy list\") or run \"bivvy init\"", config.ErrNoProject)
		}
		names = p.Names()
	}
	var out []target
	for _, name := range names {
		t, err := resolveTarget(p, name)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

func resolveTarget(p *config.Project, name string) (target, error) {
	if p != nil {
		for _, n := range p.Names() {
			if d := definition(p, n); name == n || name == d.ID {
				return target{d.ID, &d}, nil
			}
		}
	}
	// The name becomes part of a path below.
	if err := config.CheckID(name); err != nil {
		return target{}, err
	}
	if _, err := vm.Load(name); err != nil {
		if errors.Is(err, vm.ErrNotFound) {
			return target{}, fmt.Errorf("no VM named %q (see \"bivvy list\")", name)
		}
		return target{}, err
	}
	return target{id: name}, nil
}

// one resolves the single VM a command works on. The name may be left out if
// the project has only one VM.
func one(name string) (*vm.VM, error) {
	var names []string
	if name != "" {
		names = []string{name}
	}
	ts, err := targets(names)
	if err != nil {
		return nil, err
	}
	if len(ts) != 1 {
		var all []string
		for _, t := range ts {
			all = append(all, t.def.Name)
		}
		return nil, fmt.Errorf("this project has several VMs: name one of %s", strings.Join(all, ", "))
	}
	return ts[0].load()
}

func oneRunning(name string) (*vm.VM, error) {
	v, err := one(name)
	if err != nil {
		return nil, err
	}
	if !v.Running() {
		return nil, fmt.Errorf("%s is not running", v.ID)
	}
	return v, nil
}

func first(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

func completeVMs(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	var names []string
	if p, err := loadProject(); err == nil && p != nil {
		names = p.Names()
	}
	if all, err := vm.List(); err == nil {
		for _, v := range all {
			names = append(names, v.ID)
		}
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}
