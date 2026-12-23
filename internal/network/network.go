// Package network connects a VM to the outside world through passt, which
// needs no privileges.
package network

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"

	"go.virtualstaticvoid.com/bivvy/internal/config"
)

// dnsAddress is a link-local address at which passt answers DNS queries by
// forwarding them to the host's resolver. The host often has only a loopback
// resolver, which the guest cannot otherwise reach.
const dnsAddress = "169.254.1.1"

const (
	firstSSHPort = 22000
	lastSSHPort  = 22999
)

func Args(socket, address string, sshPort int, ports []config.Port) []string {
	args := []string{
		"--foreground",
		"--vhost-user",
		"--socket", socket,
		"--no-map-gw", // keep the guest away from services on the host's loopback
		"--dns-forward", dnsAddress,
		"--tcp-ports", fmt.Sprintf("%s/%d:22", address, sshPort),
	}
	for _, p := range ports {
		flag := "--tcp-ports"
		if p.Proto == "udp" {
			flag = "--udp-ports"
		}
		args = append(args, flag, fmt.Sprintf("%s/%d:%d", p.Bind, p.Host, p.Guest))
	}
	return args
}

// privilegedOffset moves host ports that only root may use: 80 becomes 8080.
const privilegedOffset = 8000

func FirstUserPort() int {
	if os.Geteuid() == 0 {
		return 1
	}
	b, err := os.ReadFile("/proc/sys/net/ipv4/ip_unprivileged_port_start")
	if err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			return n
		}
	}
	return 1024
}

// Publish returns the ports to listen on: those asked for, except that ports
// below firstUserPort are moved up.
func Publish(ports []config.Port, firstUserPort int) ([]config.Port, error) {
	out := make([]config.Port, 0, len(ports))
	for _, p := range ports {
		if p.Host < firstUserPort {
			p.Host += privilegedOffset
		}
		out = append(out, p)
	}
	for i, p := range out {
		for j, q := range out[:i] {
			if p.Bind == q.Bind && p.Host == q.Host && p.Proto == q.Proto {
				if out[i] == ports[i] {
					i, j = j, i
				}
				return nil, fmt.Errorf("host port %s needs root, and its replacement %d is published for %s", ports[i], p.Host, ports[j])
			}
		}
	}
	return out, nil
}

func CheckFree(p config.Port) error {
	addr := net.JoinHostPort(p.Bind, strconv.Itoa(p.Host))
	var err error
	if p.Proto == "udp" {
		var c net.PacketConn
		if c, err = net.ListenPacket("udp", addr); err == nil {
			c.Close()
		}
	} else {
		var l net.Listener
		if l, err = net.Listen("tcp", addr); err == nil {
			l.Close()
		}
	}
	switch {
	case err == nil:
		return nil
	case errors.Is(err, syscall.EADDRINUSE):
		return fmt.Errorf("host port %s is already in use", p)
	case errors.Is(err, syscall.EACCES):
		return fmt.Errorf("host port %s needs root: use a port above 1023", p)
	default:
		return fmt.Errorf("host port %s: %w", p, err)
	}
}

func PickSSHPort(address string, taken map[int]bool) (int, error) {
	for port := firstSSHPort; port <= lastSSHPort; port++ {
		if !taken[port] && CheckFree(config.Port{Bind: address, Host: port, Proto: "tcp"}) == nil {
			return port, nil
		}
	}
	return 0, fmt.Errorf("no free port for SSH on %s between %d and %d", address, firstSSHPort, lastSSHPort)
}
