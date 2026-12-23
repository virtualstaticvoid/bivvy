package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"go.virtualstaticvoid.com/bivvy/internal/config"
	"go.virtualstaticvoid.com/bivvy/internal/hosts"
	"go.virtualstaticvoid.com/bivvy/internal/vm"
)

// adHoc holds the flags that define a VM without a project file.
type adHoc struct {
	name    string
	noHosts bool
	vm      config.VM
}

func (a *adHoc) register(c *cobra.Command) {
	f := c.Flags()
	f.StringVar(&a.name, "name", "", "create a VM with this name, outside any project")
	f.StringVar(&a.vm.Image, "image", "", "image name, URL or file (default "+config.DefaultImage+")")
	f.IntVar(&a.vm.CPUs, "cpus", 0, "number of CPUs (default 2)")
	f.StringVar(&a.vm.Memory, "memory", "", "memory size (default 2G)")
	f.StringVar(&a.vm.Disk, "disk", "", "disk size (default 20G)")
	f.StringVar(&a.vm.User, "user", "", "login user (default bivvy)")
	f.StringVar(&a.vm.Address, "address", "", "loopback address for SSH and published ports (default "+config.DefaultAddress+")")
	f.StringArrayVar(&a.vm.Domains, "domain", nil, "name for the address, kept in /etc/hosts")
	f.BoolVar(&a.noHosts, "no-hosts", false, "leave /etc/hosts alone, and resolve the domains yourself")
	f.StringVar(&a.vm.CloudInit, "cloud-init", "", "file with extra cloud-init user-data")
	f.StringArrayVarP(&a.vm.Ports, "publish", "p", nil, "publish a port, as [bind:]host:guest[/udp]")
	f.StringArrayVarP(&a.vm.Mounts, "volume", "v", nil, "mount a host directory, as host:guest[:ro]")
}

func (a *adHoc) targets(c *cobra.Command, names []string) ([]target, error) {
	if a.name == "" {
		for _, f := range []string{"image", "cpus", "memory", "disk", "user", "address", "domain", "no-hosts", "cloud-init", "publish", "volume"} {
			if c.Flags().Changed(f) {
				return nil, fmt.Errorf("--%s needs --name; VMs of a project are defined in %s", f, config.FileName)
			}
		}
		return targets(names)
	}
	if len(names) > 0 {
		return nil, errors.New("give either --name or the names of existing VMs")
	}
	if err := config.CheckName("VM", a.name); err != nil {
		return nil, err
	}
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	if a.noHosts {
		a.vm.ManageHosts = new(bool)
	}
	spec, err := a.vm.Resolve(wd)
	if err != nil {
		return nil, err
	}
	return []target{{a.name, &vm.Definition{ID: a.name, Name: a.name, Spec: spec}}}, nil
}

func upCmd() *cobra.Command {
	var a adHoc
	c := &cobra.Command{
		Use:   "up [vm...]",
		Short: "Create, start and provision VMs",
		Long: `Create the VMs that do not exist yet, start them, wait until they are ready and
provision them the first time.`,
		ValidArgsFunction: completeVMs,
		RunE: func(c *cobra.Command, args []string) error {
			ts, err := a.targets(c, args)
			if err != nil {
				return err
			}
			// All at once, and before the slow part, in case it asks for a password.
			if err := nameTargets(c.Context(), ts, c.ErrOrStderr()); err != nil {
				return err
			}
			for _, t := range ts {
				if err := up(c.Context(), t, c.ErrOrStderr()); err != nil {
					return err
				}
			}
			return nil
		},
	}
	a.register(c)
	return c
}

func up(ctx context.Context, t target, log io.Writer) error {
	_, err := t.load()
	if errors.Is(err, vm.ErrNotFound) && t.def != nil {
		_, err = vm.Create(ctx, *t.def, log)
	}
	if err != nil {
		return err
	}
	v, err := start(ctx, t, log)
	if err != nil {
		return err
	}
	if !v.Provisioned {
		if err := vm.Provision(ctx, v.ID, log); err != nil {
			return err
		}
	}
	ready(v, log)
	return nil
}

func ready(v *vm.VM, log io.Writer) {
	fmt.Fprintf(log, "%s is ready\n", v.ID)
	for _, u := range urls(v) {
		fmt.Fprintln(log, "  "+u)
	}
}

func startNamed(ctx context.Context, t target, log io.Writer) error {
	if _, err := t.load(); err != nil {
		return err
	}
	if err := nameTargets(ctx, []target{t}, log); err != nil {
		return err
	}
	v, err := start(ctx, t, log)
	if err != nil {
		return err
	}
	ready(v, log)
	return nil
}

func start(ctx context.Context, t target, log io.Writer) (*vm.VM, error) {
	var spec *config.Spec
	if t.def != nil {
		spec = &t.def.Spec
	}
	v, started, err := vm.Start(ctx, t.id, spec, log)
	if err != nil {
		return nil, err
	}
	if !started {
		fmt.Fprintf(log, "%s is already running\n", v.ID)
	}
	// Also wait for a running VM: an earlier command may have been interrupted.
	return v, v.WaitReady(ctx, log)
}

func createCmd() *cobra.Command {
	var a adHoc
	c := &cobra.Command{
		Use:               "create [vm...]",
		Short:             "Create VMs without starting them",
		ValidArgsFunction: completeVMs,
		RunE: func(c *cobra.Command, args []string) error {
			ts, err := a.targets(c, args)
			if err != nil {
				return err
			}
			for _, t := range ts {
				_, err := t.load()
				switch {
				case err == nil:
					fmt.Fprintf(c.ErrOrStderr(), "%s already exists\n", t.id)
				case errors.Is(err, vm.ErrNotFound) && t.def != nil:
					if _, err := vm.Create(c.Context(), *t.def, c.ErrOrStderr()); err != nil {
						return err
					}
				default:
					return err
				}
			}
			return nil
		},
	}
	a.register(c)
	return c
}

func each(do func(ctx context.Context, t target, log io.Writer) error) func(*cobra.Command, []string) error {
	return func(c *cobra.Command, args []string) error {
		ts, err := targets(args)
		if err != nil {
			return err
		}
		var errs []error
		for _, t := range ts {
			if err := do(c.Context(), t, c.ErrOrStderr()); err != nil {
				errs = append(errs, err)
			}
			if c.Context().Err() != nil {
				break
			}
		}
		return errors.Join(errs...)
	}
}

func startCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "start [vm...]",
		Short:             "Start existing VMs",
		ValidArgsFunction: completeVMs,
		RunE:              each(startNamed),
	}
}

type stopFlags struct {
	force   bool
	timeout time.Duration
}

func (s *stopFlags) register(c *cobra.Command) {
	c.Flags().BoolVar(&s.force, "force", false, "cut the VM off instead of shutting it down")
	c.Flags().DurationVar(&s.timeout, "timeout", vm.DefaultStopTimeout, "how long the guest may take to shut down before it is cut off")
}

func (s *stopFlags) stop(ctx context.Context, t target, log io.Writer) error {
	if _, err := t.load(); err != nil {
		if errors.Is(err, vm.ErrNotFound) {
			fmt.Fprintf(log, "%s has not been created\n", t.id)
			return nil
		}
		return err
	}
	was, err := vm.Stop(ctx, t.id, s.force, s.timeout, log)
	if err == nil && !was {
		fmt.Fprintf(log, "%s is not running\n", t.id)
	}
	return err
}

func stopCmd() *cobra.Command {
	var s stopFlags
	c := &cobra.Command{
		Use:               "stop [vm...]",
		Short:             "Shut VMs down",
		ValidArgsFunction: completeVMs,
		RunE:              each(s.stop),
	}
	s.register(c)
	return c
}

func restartCmd() *cobra.Command {
	var s stopFlags
	c := &cobra.Command{
		Use:               "restart [vm...]",
		Short:             "Stop and start VMs, applying changed settings",
		ValidArgsFunction: completeVMs,
		RunE: each(func(ctx context.Context, t target, log io.Writer) error {
			if _, err := t.load(); err != nil {
				return err
			}
			if err := s.stop(ctx, t, log); err != nil {
				return err
			}
			return startNamed(ctx, t, log)
		}),
	}
	s.register(c)
	return c
}

func destroyCmd() *cobra.Command {
	var yes bool
	c := &cobra.Command{
		Use:               "destroy [vm...]",
		Short:             "Delete VMs, their disks and their snapshots",
		ValidArgsFunction: completeVMs,
		RunE: func(c *cobra.Command, args []string) error {
			ts, err := targets(args)
			if err != nil {
				return err
			}
			var ids []string
			specs := map[string]config.Spec{}
			for _, t := range ts {
				v, err := t.load()
				if errors.Is(err, vm.ErrNotFound) {
					continue
				}
				if err != nil {
					return err
				}
				ids = append(ids, t.id)
				specs[t.id] = v.Spec
			}
			if len(ids) == 0 {
				fmt.Fprintln(c.ErrOrStderr(), "Nothing to destroy")
				return nil
			}
			if !yes {
				if err := confirm(c, "Destroy "+strings.Join(ids, ", ")+" and everything on their disks?"); err != nil {
					return err
				}
			}
			var gone []hosts.Entry
			for _, id := range ids {
				if err := vm.Destroy(c.Context(), id, c.ErrOrStderr()); err != nil {
					return err
				}
				if !leaveHosts(id, specs[id], c.ErrOrStderr()) {
					gone = append(gone, hosts.Entry{ID: id})
				}
			}
			_, err = editHosts(c.Context(), gone, c.ErrOrStderr())
			return err
		},
	}
	c.Flags().BoolVarP(&yes, "force", "f", false, "do not ask for confirmation")
	return c
}

func confirm(c *cobra.Command, question string) error {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("refusing to continue without confirmation: use --force")
	}
	fmt.Fprintf(c.ErrOrStderr(), "%s [y/N] ", question)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
		return errors.New("cancelled")
	}
	return nil
}

func provisionCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "provision [vm...]",
		Short:             "Run the provisioning steps again",
		ValidArgsFunction: completeVMs,
		RunE: each(func(ctx context.Context, t target, log io.Writer) error {
			v, err := t.load()
			if err != nil {
				return err
			}
			if !v.Running() {
				return fmt.Errorf("%s is not running", t.id)
			}
			if t.def != nil {
				if err := vm.SetProvision(t.id, t.def); err != nil {
					return err
				}
			}
			return vm.Provision(ctx, t.id, log)
		}),
	}
}

func snapshotCmd() *cobra.Command {
	c := &cobra.Command{Use: "snapshot", Short: "Save and restore the disks of stopped VMs"}
	sub := func(use, short, done string, do func(id, name string) error) {
		c.AddCommand(&cobra.Command{
			Use: use + " [vm] <name>", Short: short, Args: cobra.RangeArgs(1, 2),
			RunE: func(c *cobra.Command, args []string) error {
				name := args[len(args)-1]
				v, err := one(first(args[:len(args)-1]))
				if err != nil {
					return err
				}
				if err := do(v.ID, name); err != nil {
					return err
				}
				fmt.Fprintf(c.ErrOrStderr(), "%s snapshot %s of %s\n", done, name, v.ID)
				return nil
			},
		})
	}
	sub("create", "Save the disk", "Created", vm.CreateSnapshot)
	sub("restore", "Put a saved disk back, losing later changes", "Restored", vm.RestoreSnapshot)
	sub("delete", "Delete a snapshot", "Deleted", vm.DeleteSnapshot)
	c.AddCommand(&cobra.Command{
		Use: "list [vm]", Aliases: []string{"ls"}, Short: "List a VM's snapshots", Args: cobra.MaximumNArgs(1),
		ValidArgsFunction: completeVMs,
		RunE: func(c *cobra.Command, args []string) error {
			v, err := one(first(args))
			if err != nil {
				return err
			}
			all, err := v.Snapshots()
			if err != nil {
				return err
			}
			rows := [][]string{{"NAME", "CREATED"}}
			for _, s := range all {
				rows = append(rows, []string{s.Name, s.Created.Format(time.DateTime)})
			}
			return table(c.OutOrStdout(), rows)
		},
	})
	return c
}
