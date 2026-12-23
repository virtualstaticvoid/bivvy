// Package seed builds the cloud-init NoCloud disk that configures a stock
// image on its first boot.
package seed

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/textproto"
	"os"
	"time"
)

type Options struct {
	InstanceID     string
	Hostname       string
	User           string
	UID            int
	AuthorizedKey  string
	HostPrivateKey string
	HostPublicKey  string
	UserData       []byte // optional extra user-data, applied after bivvy's own
}

func Write(path string, o Options) error {
	user, err := userData(o)
	if err != nil {
		return err
	}
	meta, err := json.Marshal(map[string]string{
		"instance-id":    o.InstanceID,
		"local-hostname": o.Hostname,
	})
	if err != nil {
		return err
	}
	img, err := buildISO("cidata", map[string][]byte{"meta-data": meta, "user-data": user}, time.Now())
	if err != nil {
		return err
	}
	return os.WriteFile(path, img, 0o600)
}

func userData(o Options) ([]byte, error) {
	user := map[string]any{
		"name":                o.User,
		"gecos":               "bivvy",
		"shell":               "/bin/bash",
		"sudo":                "ALL=(ALL) NOPASSWD:ALL",
		"lock_passwd":         true,
		"ssh_authorized_keys": []string{o.AuthorizedKey},
	}
	if o.UID >= 1000 { // lower values belong to the guest's system accounts
		user["uid"] = o.UID
	}
	// JSON is valid YAML, and avoids any quoting problems.
	doc, err := json.Marshal(map[string]any{
		"users":          []any{user},
		"ssh_deletekeys": true,
		"ssh_keys": map[string]string{
			"ed25519_private": o.HostPrivateKey,
			"ed25519_public":  o.HostPublicKey,
		},
	})
	if err != nil {
		return nil, err
	}
	doc = append([]byte("#cloud-config\n"), doc...)
	if len(o.UserData) == 0 {
		return doc, nil
	}

	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	add := func(name string, content []byte, merge string) error {
		// cloud-init works out the type of text/plain parts from their first line.
		h := textproto.MIMEHeader{}
		h.Set("Content-Type", `text/plain; charset="utf-8"`)
		h.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
		if merge != "" {
			h.Set("Merge-Type", merge)
		}
		p, err := w.CreatePart(h)
		if err != nil {
			return err
		}
		_, err = p.Write(content)
		return err
	}
	if err := add("bivvy.yaml", doc, ""); err != nil {
		return nil, err
	}
	// Add to bivvy's settings rather than replace them, or a "users" list in
	// the extra user-data would remove the account bivvy logs in with.
	if err := add("user-data", o.UserData, "list(append)+dict(no_replace,recurse_list)+str()"); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	head := fmt.Sprintf("Content-Type: multipart/mixed; boundary=%q\nMIME-Version: 1.0\n\n", w.Boundary())
	return append([]byte(head), body.Bytes()...), nil
}
