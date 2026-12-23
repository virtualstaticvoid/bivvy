package sshx

import (
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestNewKey(t *testing.T) {
	priv, pub, err := NewKey("bivvy")
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.ParsePrivateKey([]byte(priv))
	if err != nil {
		t.Fatal(err)
	}
	key, comment, _, _, err := ssh.ParseAuthorizedKey([]byte(pub))
	if err != nil || comment != "bivvy" {
		t.Fatalf("comment %q, %v", comment, err)
	}
	if string(key.Marshal()) != string(signer.PublicKey().Marshal()) {
		t.Error("the keys do not match")
	}
}

func TestQuote(t *testing.T) {
	argv := []string{"a b", "it's", "$HOME", "", "x\ny", "*"}
	out, err := exec.Command("sh", "-c", `printf '<%s>' `+Quote(argv)).Output()
	if err != nil {
		t.Fatal(err)
	}
	if want := "<" + strings.Join(argv, "><") + ">"; string(out) != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

func TestConfig(t *testing.T) {
	c := Target{ID: "x", User: "u", Address: "127.0.2.1", Port: 1, KeyFile: "/a b/100%", KnownHosts: "/k"}.Config()
	for _, want := range []string{"Host bivvy-x\n", "HostName 127.0.2.1\n", `IdentityFile "/a b/100%%"`, "StrictHostKeyChecking yes"} {
		if !strings.Contains(c, want) {
			t.Errorf("missing %q in:\n%s", want, c)
		}
	}
}
