// Package hypervisor runs and controls cloud-hypervisor.
package hypervisor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

type Config struct {
	APISocket string
	Firmware  string
	CPUs      int
	Memory    uint64
	Disk      string
	Seed      string
	NetSocket string
	MAC       string
	Shares    []Share
	Console   string
}

type Share struct{ Tag, Socket string }

func (c Config) Args() []string {
	args := []string{
		"--api-socket", "path=" + c.APISocket,
		"--firmware", c.Firmware,
		"--cpus", fmt.Sprintf("boot=%d", c.CPUs),
		// vhost-user back ends need to see the guest's memory.
		"--memory", fmt.Sprintf("size=%d,shared=on", c.Memory),
		"--disk",
		fmt.Sprintf("path=%s,image_type=qcow2,backing_files=on", c.Disk),
		fmt.Sprintf("path=%s,image_type=raw,readonly=on", c.Seed),
		// The firmware only drives devices on the first PCI segment, so it leaves
		// this one to the guest's kernel. It must: passt before May 2026 crashes
		// if a connection arrives while the firmware's network driver is active.
		"--platform", "num_pci_segments=2",
		"--net", fmt.Sprintf("vhost_user=on,socket=%s,mac=%s,pci_segment=1", c.NetSocket, c.MAC),
		"--serial", "file=" + c.Console,
		"--console", "off",
		"--guest-shutdown-action", "exit-vmm",
		// The helper daemons do not survive a VM reset, so on a guest reboot
		// the VMM parks the VM and the supervisor restarts everything.
		"--guest-reset-action", "shutdown-vm",
	}
	if len(c.Shares) > 0 {
		args = append(args, "--fs")
		for _, s := range c.Shares {
			args = append(args, fmt.Sprintf("tag=%s,socket=%s", s.Tag, s.Socket))
		}
	}
	return args
}

type Client struct{ http http.Client }

func NewClient(socket string) *Client {
	return &Client{http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", socket)
			},
		},
	}}
}

func (c *Client) call(ctx context.Context, method, name string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost/api/v1/"+name, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s: %s: %s", name, resp.Status, body)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(body, out)
}

// State returns the VM's state, such as "Running" or "Shutdown".
func (c *Client) State(ctx context.Context) (string, error) {
	var info struct {
		State string `json:"state"`
	}
	err := c.call(ctx, http.MethodGet, "vm.info", &info)
	return info.State, err
}

// PowerButton asks the guest to shut down.
func (c *Client) PowerButton(ctx context.Context) error {
	return c.call(ctx, http.MethodPut, "vm.power-button", nil)
}

// Shutdown ends the VMM at once, like pulling the plug.
func (c *Client) Shutdown(ctx context.Context) error {
	return c.call(ctx, http.MethodPut, "vmm.shutdown", nil)
}
