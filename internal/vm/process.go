package vm

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"go.virtualstaticvoid.com/bivvy/internal/paths"
)

// maxSocketPath is the longest path that fits in a sockaddr_un.
const maxSocketPath = 107

// runDir holds the VM's sockets. The name is short because socket paths are
// limited to 107 bytes.
func (v *VM) runDir() string {
	return filepath.Join(paths.Run(), fmt.Sprintf("%x", sha256.Sum256([]byte(v.ID)))[:10])
}

func (v *VM) socket(name string) string { return filepath.Join(v.runDir(), name+".sock") }

func (v *VM) checkSocketPath() error {
	// passt adds ".repair" to its socket's path.
	if p := v.socket("net") + ".repair"; len(p) > maxSocketPath {
		return fmt.Errorf("%s is too long for a socket: set XDG_DATA_HOME to a shorter path", p)
	}
	return nil
}

// process identifies a process even after its PID has been reused.
type process struct {
	PID   int    `json:"pid"`
	Start string `json:"start"`
}

func startTime(pid int) (string, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", err
	}
	// The second field is the command in parentheses and may contain spaces.
	fields := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
	if len(fields) < 20 {
		return "", fmt.Errorf("unexpected contents in /proc/%d/stat", pid)
	}
	return fields[19], nil // field 22 of the whole line
}

func (v *VM) processFile() string { return filepath.Join(v.runDir(), "processes.json") }

// recordProcesses remembers the supervisor and its children, so that they can
// be cleaned up if the supervisor is killed.
func (v *VM) recordProcesses(pids []int) error {
	var list []process
	for _, pid := range pids {
		if start, err := startTime(pid); err == nil {
			list = append(list, process{pid, start})
		}
	}
	b, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return os.WriteFile(v.processFile(), b, 0o600)
}

func (v *VM) reap() error {
	b, err := os.ReadFile(v.processFile())
	if err == nil {
		var list []process
		if err := json.Unmarshal(b, &list); err == nil {
			for _, p := range list {
				if start, err := startTime(p.PID); err == nil && start == p.Start {
					_ = syscall.Kill(p.PID, syscall.SIGKILL) // may have just ended
				}
			}
		}
	}
	return os.RemoveAll(v.runDir())
}
