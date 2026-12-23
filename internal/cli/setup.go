package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"go.virtualstaticvoid.com/bivvy/internal/config"
	"go.virtualstaticvoid.com/bivvy/internal/image"
	"go.virtualstaticvoid.com/bivvy/internal/network"
	"go.virtualstaticvoid.com/bivvy/internal/paths"
	"go.virtualstaticvoid.com/bivvy/internal/tools"
	"go.virtualstaticvoid.com/bivvy/internal/vm"
)

func initCmd() *cobra.Command {
	return &cobra.Command{
		Use: "init [image]", Short: "Write a starter " + config.FileName, Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			ref := config.DefaultImage
			if len(args) > 0 {
				ref = args[0]
			}
			f, err := os.OpenFile(config.FileName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
			if errors.Is(err, os.ErrExist) {
				return fmt.Errorf("%s already exists", config.FileName)
			}
			if err != nil {
				return err
			}
			defer f.Close()
			if _, err := fmt.Fprintf(f, config.Starter, ref); err != nil {
				return err
			}
			fmt.Fprintf(c.ErrOrStderr(), "Wrote %s. Run \"bivvy up\" to start the VM.\n", config.FileName)
			return f.Close()
		},
	}
}

func validateCmd() *cobra.Command {
	return &cobra.Command{
		Use: "validate", Short: "Check " + config.FileName, Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := loadProject()
			if err != nil {
				return err
			}
			if p == nil {
				return config.ErrNoProject
			}
			fmt.Fprintf(c.OutOrStdout(), "%s is valid: %s\n", filepath.Join(p.Dir, config.FileName), strings.Join(p.Names(), ", "))
			return nil
		},
	}
}

func doctorCmd() *cobra.Command {
	return &cobra.Command{
		Use: "doctor", Short: "Check that this host can run VMs", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			failed := false
			report := func(name, detail string, err error) {
				mark := "ok  "
				if err != nil {
					mark, detail, failed = "FAIL", err.Error(), true
				}
				fmt.Fprintf(c.OutOrStdout(), "%s  %-18s %s\n", mark, name, detail)
			}
			report("kvm", "/dev/kvm", tools.CheckKVM())
			for _, h := range []tools.Host{tools.Passt, tools.Virtiofsd, tools.SSH, tools.SCP} {
				p, err := h.Find()
				if err == nil && h.Name == tools.Passt.Name {
					err = tools.CheckPasst(p)
				}
				report(h.Name, p, err)
			}
			vmm, firmware, err := tools.Downloads()
			if err != nil {
				report("downloads", "", err)
			} else {
				for _, d := range []tools.Download{vmm, firmware} {
					detail := d.Version
					if d.Custom {
						detail += " (set in " + paths.Downloads() + ")"
					}
					if _, err := os.Stat(d.Path()); err != nil {
						detail += ", will be downloaded when first needed"
					}
					report(d.Name, detail, nil)
					fmt.Fprintf(c.OutOrStdout(), "        url     %s\n        sha256  %s\n", d.URL, d.SHA256)
				}
			}
			ports := "every port can be published"
			if n := network.FirstUserPort(); n > 80 {
				ports = fmt.Sprintf("those below %d need root, so 80 is published as 8080\n        change  echo net.ipv4.ip_unprivileged_port_start=80 | sudo tee /etc/sysctl.d/50-unprivileged-ports.conf && sudo sysctl --system", n)
			}
			report("ports", ports, nil)
			report("directories", paths.Data(), paths.Check())
			if failed {
				return errors.New("this host cannot run every kind of VM yet")
			}
			return nil
		},
	}
}

func imageCmd() *cobra.Command {
	c := &cobra.Command{Use: "image", Short: "Manage downloaded images"}
	c.AddCommand(
		&cobra.Command{
			Use: "list", Aliases: []string{"ls"}, Short: "List known and downloaded images", Args: cobra.NoArgs,
			RunE: func(c *cobra.Command, _ []string) error {
				known, err := image.Catalogue()
				if err != nil {
					return err
				}
				cached, err := image.Cached()
				if err != nil {
					return err
				}
				rows := [][]string{{"IMAGE", "DIGEST", "SIZE", "PULLED"}}
				for _, img := range cached {
					size := "?"
					if st, err := os.Stat(img.Path()); err == nil {
						size = fmt.Sprintf("%d MiB", st.Size()>>20)
					}
					rows = append(rows, []string{img.Ref, img.Digest[:12], size, img.Pulled.Format(time.DateTime)})
					delete(known, img.Ref)
				}
				var rest []string
				for ref := range known {
					rest = append(rest, ref)
				}
				slices.Sort(rest)
				for _, ref := range rest {
					rows = append(rows, []string{ref, "-", "-", "-"})
				}
				return table(c.OutOrStdout(), rows)
			},
		},
		&cobra.Command{
			Use: "pull <image>...", Short: "Download images, or update them for new VMs", Args: cobra.MinimumNArgs(1),
			RunE: func(c *cobra.Command, args []string) error {
				for _, ref := range args {
					if strings.HasPrefix(ref, "./") || strings.HasPrefix(ref, "../") {
						abs, err := filepath.Abs(ref)
						if err != nil {
							return err
						}
						ref = abs
					}
					if _, err := image.Pull(c.Context(), ref, c.ErrOrStderr()); err != nil {
						return err
					}
				}
				return nil
			},
		},
		&cobra.Command{
			Use: "rm <image|digest>...", Short: "Delete downloaded images that no VM uses", Args: cobra.MinimumNArgs(1),
			RunE: func(c *cobra.Command, args []string) error {
				for _, arg := range args {
					if err := removeImages(c, arg); err != nil {
						return err
					}
				}
				return nil
			},
		},
	)
	return c
}

func removeImages(c *cobra.Command, arg string) error {
	cached, err := image.Cached()
	if err != nil {
		return err
	}
	vms, err := vm.List()
	if err != nil {
		return err
	}
	found := false
	for _, img := range cached {
		if img.Ref != arg && (len(arg) < 6 || !strings.HasPrefix(img.Digest, arg)) {
			continue
		}
		found = true
		for _, v := range vms {
			if v.UsesImage(img) {
				return fmt.Errorf("%s (%s) is in use by %s", img.Ref, img.Digest[:12], v.ID)
			}
		}
		if err := image.Remove(img); err != nil {
			return err
		}
		fmt.Fprintf(c.ErrOrStderr(), "Removed %s (%s)\n", img.Ref, img.Digest[:12])
	}
	if !found {
		return fmt.Errorf("%q has not been downloaded", arg)
	}
	return nil
}
