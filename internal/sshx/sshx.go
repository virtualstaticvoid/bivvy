// Package sshx reaches the guest with the system's ssh and scp.
package sshx

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"go.virtualstaticvoid.com/bivvy/internal/tools"
)

type Target struct {
	ID         string // names the host key
	User       string
	Address    string
	Port       int
	KeyFile    string
	KnownHosts string
}

func NewKey(comment string) (private, public string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	block, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return "", "", err
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", "", err
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
	return string(pem.EncodeToMemory(block)), line + " " + comment, nil
}

func (t Target) alias() string { return "bivvy-" + t.ID }

func (t Target) KnownHostsLine(public string) string {
	return t.alias() + " " + public + "\n"
}

// option is an ssh_config setting; paths are quoted and have % escaped.
type option struct{ key, value string }

func (t Target) options() []option {
	file := func(p string) string { return `"` + strings.ReplaceAll(p, "%", "%%") + `"` }
	return []option{
		{"HostName", t.Address},
		{"Port", fmt.Sprint(t.Port)},
		{"User", t.User},
		{"IdentityFile", file(t.KeyFile)},
		{"IdentitiesOnly", "yes"},
		{"UserKnownHostsFile", file(t.KnownHosts)},
		{"HostKeyAlias", t.alias()},
		{"StrictHostKeyChecking", "yes"},
		{"PreferredAuthentications", "publickey"},
		{"LogLevel", "ERROR"},
	}
}

func (t Target) Config() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Host %s\n", t.alias())
	for _, o := range t.options() {
		fmt.Fprintf(&b, "  %s %s\n", o.key, o.value)
	}
	return b.String()
}

// args ignores the user's own ssh_config, so its settings cannot get in the way.
func (t Target) args() []string {
	args := []string{"-F", "/dev/null"}
	for _, o := range t.options() {
		args = append(args, "-o", o.key+"="+o.value)
	}
	return args
}

// Quote joins argv into a command line that a POSIX shell splits back into argv.
func Quote(argv []string) string {
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}

// Command prepares an ssh session. An empty command starts a login shell.
func (t Target) Command(ctx context.Context, tty bool, command string) (*exec.Cmd, error) {
	bin, err := tools.SSH.Find()
	if err != nil {
		return nil, err
	}
	args := t.args()
	if tty {
		args = append(args, "-t")
	} else {
		args = append(args, "-T")
	}
	args = append(args, t.alias())
	if command != "" {
		args = append(args, command)
	}
	return exec.CommandContext(ctx, bin, args...), nil
}

func (t Target) Run(ctx context.Context, command string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd, err := t.Command(ctx, false, command)
	if err != nil {
		return err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	return cmd.Run()
}

func (t Target) Path(p string) string { return t.alias() + ":" + p }

// Copy runs scp, recursively. One of the paths should come from Path.
func (t Target) Copy(ctx context.Context, src, dst string) error {
	bin, err := tools.SCP.Find()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, append(t.args(), "-r", "--", src, dst)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

// Wait blocks until the guest accepts a login. It gives up when ctx ends or
// alive reports an error.
func (t Target) Wait(ctx context.Context, alive func() error) error {
	for {
		attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
		var stderr bytes.Buffer
		err := t.Run(attempt, "true", nil, nil, &stderr)
		cancel()
		if err == nil {
			return nil
		}
		if err := alive(); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the guest did not accept SSH in time (last error: %s)", strings.TrimSpace(stderr.String()))
		case <-time.After(500 * time.Millisecond):
		}
	}
}
