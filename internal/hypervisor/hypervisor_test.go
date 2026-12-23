package hypervisor

import (
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestArgs(t *testing.T) {
	got := strings.Join(Config{
		CPUs: 2, Memory: 1 << 30, Disk: "/d", Seed: "/s", NetSocket: "/n", MAC: "m",
		Shares: []Share{{"t", "/f"}},
	}.Args(), " ")
	for _, want := range []string{
		"size=1073741824,shared=on", "path=/d,image_type=qcow2,backing_files=on",
		"num_pci_segments=2", "vhost_user=on,socket=/n,mac=m,pci_segment=1", "--fs tag=t,socket=/f",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
}

func TestClient(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/vm.info", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"state":"Running","config":{}}`))
	})
	mux.HandleFunc("PUT /api/v1/vm.power-button", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "not booted", http.StatusInternalServerError)
	})
	go http.Serve(l, mux) //nolint:errcheck,gosec // ends with the listener
	defer l.Close()

	c := NewClient(sock)
	if s, err := c.State(t.Context()); err != nil || s != "Running" {
		t.Errorf("got %q, %v", s, err)
	}
	if err := c.PowerButton(t.Context()); err == nil || !strings.Contains(err.Error(), "not booted") {
		t.Errorf("got %v", err)
	}
}
