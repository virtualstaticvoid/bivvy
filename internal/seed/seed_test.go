package seed

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
	"time"
)

var opts = Options{
	InstanceID: "i-1", Hostname: "web", User: "bivvy", UID: 1000,
	AuthorizedKey: "ssh-ed25519 AAAA", HostPrivateKey: "PRIV\n", HostPublicKey: "PUB",
}

func TestUserData(t *testing.T) {
	b, err := userData(opts)
	if err != nil {
		t.Fatal(err)
	}
	body, ok := strings.CutPrefix(string(b), "#cloud-config\n")
	if !ok {
		t.Fatalf("missing header: %s", b)
	}
	var doc struct {
		Users []struct {
			Name string
			UID  int
		}
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Users[0].Name != "bivvy" || doc.Users[0].UID != 1000 {
		t.Errorf("got %+v", doc.Users)
	}
}

func TestUserDataMerged(t *testing.T) {
	o := opts
	o.UserData = []byte("#cloud-config\npackages: [git]\n")
	b, err := userData(o)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	_, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	r := multipart.NewReader(msg.Body, params["boundary"])
	if _, err := r.NextPart(); err != nil {
		t.Fatal(err)
	}
	p, err := r.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := io.ReadAll(p); !bytes.Equal(got, o.UserData) {
		t.Errorf("got %q", got)
	}
	if !strings.Contains(p.Header.Get("Merge-Type"), "append") {
		t.Error("the extra user-data would replace bivvy's own")
	}
}

func TestISO(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 5000)
	img, err := buildISO("cidata", map[string][]byte{"user-data": big, "meta-data": []byte("m")}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(img)%sector != 0 {
		t.Errorf("size %d is not a whole number of sectors", len(img))
	}
	pvd := img[16*sector:]
	if string(pvd[1:6]) != "CD001" || string(pvd[40:46]) != "cidata" {
		t.Error("bad volume descriptor")
	}
	if n := binary.LittleEndian.Uint32(pvd[80:]); int(n)*sector != len(img) {
		t.Errorf("volume size %d sectors, image %d bytes", n, len(img))
	}
	i := bytes.Index(img, []byte("USER-DATA.;1"))
	if i < 0 {
		t.Fatal("no entry for user-data")
	}
	rec := img[i-33:]
	off, size := binary.LittleEndian.Uint32(rec[2:]), binary.LittleEndian.Uint32(rec[10:])
	if !bytes.Equal(img[off*sector:off*sector+size], big) {
		t.Error("contents differ")
	}
}
