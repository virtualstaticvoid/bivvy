package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"go.virtualstaticvoid.com/bivvy/internal/sshx"
	"go.virtualstaticvoid.com/bivvy/internal/vm"
)

func isTerminal() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
}

func session(v *vm.VM, tty bool, command string) error {
	// Ctrl-C belongs to the remote command, so it must not end ssh through ctx.
	cmd, err := v.SSH().Command(context.Background(), tty, command)
	if err != nil {
		return err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return passExit(cmd.Run())
}

func sshCmd() *cobra.Command {
	return &cobra.Command{
		Use: "ssh [vm]", Aliases: []string{"shell"}, Short: "Open a shell in a VM", Args: cobra.MaximumNArgs(1),
		ValidArgsFunction: completeVMs,
		RunE: func(_ *cobra.Command, args []string) error {
			v, err := oneRunning(first(args))
			if err != nil {
				return err
			}
			return session(v, isTerminal(), "")
		},
	}
}

func execCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "exec [vm] -- <command> [args...]",
		Short: "Run a command in a VM",
		Long: `Run a command in a VM and exit with its status. The arguments reach the command
unchanged; use "sh -c" for pipes and other shell syntax.`,
		Example: `  bivvy exec -- uname -a
  bivvy exec web -- sh -c 'ps aux | grep nginx'`,
		ValidArgsFunction: completeVMs,
		RunE: func(c *cobra.Command, args []string) error {
			dash := c.ArgsLenAtDash()
			if dash < 0 || dash > 1 || dash == len(args) {
				return errors.New("usage: bivvy exec [vm] -- <command> [args...]")
			}
			v, err := oneRunning(first(args[:dash]))
			if err != nil {
				return err
			}
			return session(v, isTerminal(), sshx.Quote(args[dash:]))
		},
	}
}

// remotePath splits "vm:path". Like scp, it takes a name with a slash before
// the colon as a local path.
func remotePath(arg string) (name, path string, ok bool) {
	name, path, ok = strings.Cut(arg, ":")
	if !ok || strings.Contains(name, "/") {
		return "", "", false
	}
	return name, path, true
}

func cpCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "cp <source> <destination>",
		Short: "Copy files between the host and a VM",
		Long: `Copy files or directories between the host and a VM. Write the path in the VM as
vm:path, or as :path if the project has only one VM. Relative paths start at the
user's home directory.`,
		Example: `  bivvy cp ./site web:/tmp/site
  bivvy cp :/var/log/syslog .`,
		Args: cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			var v *vm.VM
			paths := make([]string, 2)
			for i, arg := range args {
				name, path, ok := remotePath(arg)
				if !ok {
					paths[i] = arg
					if !strings.HasPrefix(arg, "/") {
						paths[i] = "./" + arg // so that scp sees no option or host in it
					}
					continue
				}
				if v != nil {
					return errors.New("cannot copy from one VM to another: copy to the host first")
				}
				var err error
				if v, err = oneRunning(name); err != nil {
					return err
				}
				if path == "" {
					path = "."
				}
				paths[i] = v.SSH().Path(path)
			}
			if v == nil {
				return errors.New("one of the paths must be in a VM, written as vm:path")
			}
			return passExit(v.SSH().Copy(c.Context(), paths[0], paths[1]))
		},
	}
}

func sshConfigCmd() *cobra.Command {
	return &cobra.Command{
		Use: "ssh-config [vm...]", Short: "Print OpenSSH settings for reaching VMs with other tools",
		Example: `  bivvy ssh-config >> ~/.ssh/config
  ssh bivvy-myapp-web`,
		ValidArgsFunction: completeVMs,
		RunE: func(c *cobra.Command, args []string) error {
			ts, err := targets(args)
			if err != nil {
				return err
			}
			for _, t := range ts {
				v, err := t.load()
				if err != nil {
					return err
				}
				fmt.Fprintln(c.OutOrStdout(), v.SSH().Config())
			}
			return nil
		},
	}
}

func logsCmd() *cobra.Command {
	var follow, raw bool
	c := &cobra.Command{
		Use: "logs [vm]", Short: "Show a VM's console output since it last booted", Args: cobra.MaximumNArgs(1),
		ValidArgsFunction: completeVMs,
		RunE: func(c *cobra.Command, args []string) error {
			v, err := one(first(args))
			if err != nil {
				return err
			}
			f, err := os.Open(v.ConsoleLog())
			if errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("%s has not been started yet", v.ID)
			}
			if err != nil {
				return err
			}
			defer f.Close()
			if raw {
				return tail(c.Context(), c.OutOrStdout(), f, follow, v.Running)
			}
			out := &plainWriter{out: c.OutOrStdout()}
			if err := tail(c.Context(), out, f, follow, v.Running); err != nil {
				return err
			}
			return out.endLine()
		},
	}
	c.Flags().BoolVarP(&follow, "follow", "f", false, "keep showing new output until the VM stops")
	c.Flags().BoolVar(&raw, "raw", false, "keep the guest's terminal control sequences, which can upset your terminal")
	return c
}

func tail(ctx context.Context, out io.Writer, f *os.File, follow bool, running func() bool) error {
	var pos int64
	for {
		more := follow && running() // before copying, to catch the last output
		n, err := io.Copy(out, f)
		if err != nil {
			return err
		}
		pos += n
		if !more {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(250 * time.Millisecond):
		}
		// The file starts over when the guest reboots.
		if st, err := f.Stat(); err == nil && st.Size() < pos {
			if pos, err = f.Seek(0, io.SeekStart); err != nil {
				return err
			}
		}
	}
}
