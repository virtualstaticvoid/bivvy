// Package disk creates and copies VM disk images.
package disk

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

const (
	qcow2Magic  = 0x514649fb // "QFI\xfb"
	clusterBits = 16
	clusterSize = 1 << clusterBits
	headerSize  = 104
	extBacking  = 0xE2792ACA
	maxBacking  = 1023
)

type header struct {
	Magic, Version        uint32
	BackingOffset         uint64
	BackingSize           uint32
	ClusterBits           uint32
	Size                  uint64
	CryptMethod           uint32
	L1Size                uint32
	L1Offset              uint64
	RefcountTableOffset   uint64
	RefcountTableClusters uint32
	Snapshots             uint32
	SnapshotsOffset       uint64
	Incompatible          uint64
	Compatible            uint64
	Autoclear             uint64
	RefcountOrder         uint32
	HeaderLength          uint32
}

type Info struct {
	Format string // "qcow2" or "raw"
	Size   uint64 // virtual size in bytes
}

func Inspect(path string) (Info, error) {
	f, err := os.Open(path)
	if err != nil {
		return Info{}, err
	}
	defer f.Close()

	buf := make([]byte, 512)
	if _, err := io.ReadFull(f, buf); err != nil {
		return Info{}, fmt.Errorf("%s is too small to be a disk image", path)
	}
	if binary.BigEndian.Uint32(buf) == qcow2Magic {
		return Info{Format: "qcow2", Size: binary.BigEndian.Uint64(buf[24:])}, nil
	}
	if buf[510] == 0x55 && buf[511] == 0xAA { // MBR, or the protective MBR of a GPT disk
		st, err := f.Stat()
		if err != nil {
			return Info{}, err
		}
		return Info{Format: "raw", Size: uint64(st.Size())}, nil
	}
	return Info{}, fmt.Errorf("%s is neither a qcow2 image nor a bootable raw disk image (compressed images must be unpacked first)", path)
}

// CreateOverlay writes an empty qcow2 image of the given virtual size whose
// contents come from the backing image until they are overwritten.
func CreateOverlay(path, backing, backingFormat string, size uint64) error {
	if len(backing) > maxBacking {
		return fmt.Errorf("image path is longer than %d bytes: %s", maxBacking, backing)
	}
	if size == 0 || size%512 != 0 {
		return fmt.Errorf("disk size %d is not a multiple of 512", size)
	}

	// Layout: header, refcount table, refcount block, L1 table.
	l2Coverage := uint64(clusterSize) * (clusterSize / 8)
	l1Entries := (size + l2Coverage - 1) / l2Coverage
	l1Clusters := (l1Entries*8 + clusterSize - 1) / clusterSize
	clusters := 3 + l1Clusters
	if clusters > clusterSize/2 {
		return errors.New("disk size is too large")
	}

	var ext bytes.Buffer
	put := func(v any) { _ = binary.Write(&ext, binary.BigEndian, v) } // cannot fail on a Buffer
	put(uint32(extBacking))
	put(uint32(len(backingFormat)))
	ext.WriteString(backingFormat)
	ext.Write(make([]byte, (8-len(backingFormat)%8)%8))
	put(uint64(0)) // end of extensions

	h := header{
		Magic: qcow2Magic, Version: 3,
		BackingOffset: uint64(headerSize + ext.Len()), BackingSize: uint32(len(backing)),
		ClusterBits: clusterBits, Size: size,
		L1Size: uint32(l1Entries), L1Offset: 3 * clusterSize,
		RefcountTableOffset: clusterSize, RefcountTableClusters: 1,
		RefcountOrder: 4, HeaderLength: headerSize,
	}

	img := make([]byte, clusters*clusterSize)
	var head bytes.Buffer
	if err := binary.Write(&head, binary.BigEndian, h); err != nil {
		return err
	}
	head.Write(ext.Bytes())
	head.WriteString(backing)
	copy(img, head.Bytes())
	binary.BigEndian.PutUint64(img[clusterSize:], 2*clusterSize)
	for i := range clusters {
		binary.BigEndian.PutUint16(img[2*clusterSize+2*i:], 1)
	}
	return os.WriteFile(path, img, 0o600)
}
