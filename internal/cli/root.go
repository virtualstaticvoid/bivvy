// Package cli is bivvy's command line.
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"go.virtualstaticvoid.com/bivvy/internal/vm"
)

var version = "dev" // set by the build

// exitCode makes bivvy exit with a status without printing an error.
type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

// passExit turns the exit status of a child that spoke for itself into bivvy's own.
func passExit(err error) error {
	var e *exec.ExitError
	if errors.As(err, &e) && e.ExitCode() > 0 {
		return exitCode(e.ExitCode())
	}
	return err
}

func Main() int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if len(os.Args) == 3 && os.Args[1] == vm.SuperviseCommand {
		cancel() // the supervisor handles signals itself
		syscall.CloseOnExec(vm.ReportFD)
		if vm.Supervise(os.Args[2], os.NewFile(vm.ReportFD, "report")) != nil {
			return 1
		}
		return 0
	}

	err := newRoot().ExecuteContext(ctx)
	var code exitCode
	switch {
	case err == nil:
		return 0
	case errors.As(err, &code):
		return int(code)
	case ctx.Err() != nil:
		fmt.Fprintln(os.Stderr, "Interrupted")
		return 130
	default:
		fmt.Fprintln(os.Stderr, "Error:", err)
		return 1
	}
}

const (
	groupVM      = "vm"
	groupUse     = "use"
	groupProject = "project"
)

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:   "bivvy",
		Short: "Lightweight Linux VMs from stock cloud images",
		Long: `bivvy runs lightweight Linux VMs from stock cloud images, without root and
without a daemon.

Describe a project's VMs in bivvy.yaml and run "bivvy up", or name a VM of its
own: "bivvy up --name box --image debian:13".`,
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddGroup(
		&cobra.Group{ID: groupVM, Title: "Manage VMs:"},
		&cobra.Group{ID: groupUse, Title: "Use VMs:"},
		&cobra.Group{ID: groupProject, Title: "Set up:"},
	)
	add := func(group string, cmds ...*cobra.Command) {
		for _, c := range cmds {
			c.GroupID = group
			root.AddCommand(c)
		}
	}
	add(groupVM, upCmd(), createCmd(), startCmd(), stopCmd(), restartCmd(), destroyCmd(), listCmd(), statusCmd(), provisionCmd(), snapshotCmd())
	add(groupUse, sshCmd(), execCmd(), cpCmd(), logsCmd(), sshConfigCmd())
	add(groupProject, initCmd(), validateCmd(), doctorCmd(), imageCmd(), hostsCmd())
	root.AddCommand(editHostsCmd())
	return root
}
