package network

import (
	"net"
	"slices"
	"strings"
	"testing"

	"go.virtualstaticvoid.com/bivvy/internal/config"
)

func TestArgs(t *testing.T) {
	args := Args("/s", "127.0.2.1", 22001, []config.Port{
		{Bind: "0.0.0.0", Host: 8080, Guest: 80, Proto: "tcp"},
		{Bind: "::1", Host: 53, Guest: 53, Proto: "udp"},
	})
	if !slices.Contains(args, "--no-map-gw") {
		t.Error("the guest could reach the host's loopback")
	}
	got := strings.Join(args, " ")
	for _, want := range []string{
		"--tcp-ports 127.0.2.1/22001:22", "--tcp-ports 0.0.0.0/8080:80", "--udp-ports ::1/53:53",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
}

func TestPortsInUse(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	p := config.Port{Bind: "127.0.0.1", Host: l.Addr().(*net.TCPAddr).Port, Guest: 1, Proto: "tcp"}
	if err := CheckFree(p); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Errorf("got %v", err)
	}
	first, err := PickSSHPort("127.0.0.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := PickSSHPort("127.0.0.1", map[int]bool{first: true}); err != nil || second == first {
		t.Errorf("got %d again, %v", second, err)
	}
}

func TestPublish(t *testing.T) {
	port := func(bind string, host int) config.Port {
		return config.Port{Bind: bind, Host: host, Guest: 1, Proto: "tcp"}
	}
	in := []config.Port{port("127.0.0.1", 80), port("127.0.0.1", 443), port("127.0.0.1", 5432), port("127.0.0.2", 8080)}
	got, err := Publish(in, 1024)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []int{8080, 8443, 5432, 8080} {
		if got[i].Host != want {
			t.Errorf("%s became %d, want %d", in[i], got[i].Host, want)
		}
	}
	if got, err := Publish(in, 80); err != nil || got[0].Host != 80 {
		t.Errorf("port 80 is allowed: got %v, %v", got, err)
	}
	for _, in := range [][]config.Port{
		{port("127.0.0.1", 80), port("127.0.0.1", 8080)},
		{port("127.0.0.1", 8080), port("127.0.0.1", 80)},
	} {
		if _, err := Publish(in, 1024); err == nil || !strings.HasPrefix(err.Error(), "host port 127.0.0.1:80->") {
			t.Errorf("%v: got error %v", in, err)
		}
	}
}
