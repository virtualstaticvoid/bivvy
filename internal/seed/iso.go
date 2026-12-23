package seed

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
	"time"
)

const sector = 2048

// buildISO returns a minimal ISO 9660 image holding files in its root
// directory. Names are stored as "USER-DATA.;1", the relaxed form mkisofs also
// writes, which Linux presents as "user-data".
func buildISO(label string, files map[string][]byte, now time.Time) ([]byte, error) {
	const (
		pvdSector  = 16
		endSector  = 17
		pathLE     = 18
		pathBE     = 19
		rootSector = 20
		dataSector = 21
	)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)

	now = now.UTC()
	record := func(id string, extent, size int, dir bool) []byte {
		n := 33 + len(id)
		n += n % 2
		r := make([]byte, n)
		r[0] = byte(n)
		bothEndian32(r[2:], extent)
		bothEndian32(r[10:], size)
		copy(r[18:], []byte{
			byte(now.Year() - 1900), byte(now.Month()), byte(now.Day()),
			byte(now.Hour()), byte(now.Minute()), byte(now.Second()), 0,
		})
		if dir {
			r[25] = 2
		}
		bothEndian16(r[28:], 1)
		r[32] = byte(len(id))
		copy(r[33:], id)
		return r
	}

	var root, data bytes.Buffer
	root.Write(record("\x00", rootSector, sector, true))
	root.Write(record("\x01", rootSector, sector, true))
	next := dataSector
	for _, name := range names {
		content := files[name]
		root.Write(record(strings.ToUpper(name)+".;1", next, len(content), false))
		data.Write(content)
		data.Write(make([]byte, (sector-len(content)%sector)%sector))
		next = dataSector + data.Len()/sector
	}
	if root.Len() > sector {
		return nil, fmt.Errorf("too many seed files: %d", len(files))
	}

	img := make([]byte, dataSector*sector, dataSector*sector+data.Len())
	pvd := img[pvdSector*sector:]
	pvd[0] = 1
	copy(pvd[1:], "CD001\x01")
	fill := func(from, to int, s string) {
		for i := from; i < to; i++ {
			pvd[i] = ' '
		}
		copy(pvd[from:to], s)
	}
	fill(8, 40, "LINUX")
	fill(40, 72, label)
	bothEndian32(pvd[80:], next)
	bothEndian16(pvd[120:], 1)
	bothEndian16(pvd[124:], 1)
	bothEndian16(pvd[128:], sector)
	bothEndian32(pvd[132:], 10) // size of the path table
	binary.LittleEndian.PutUint32(pvd[140:], pathLE)
	binary.BigEndian.PutUint32(pvd[148:], pathBE)
	copy(pvd[156:], record("\x00", rootSector, sector, true))
	fill(190, 813, "")
	stamp := now.Format("20060102150405") + "00\x00"
	copy(pvd[813:], stamp)
	copy(pvd[830:], stamp)
	copy(pvd[847:], "0000000000000000\x00")
	copy(pvd[864:], "0000000000000000\x00")
	pvd[881] = 1

	copy(img[endSector*sector:], "\xffCD001\x01")

	le, be := img[pathLE*sector:], img[pathBE*sector:]
	le[0], be[0] = 1, 1
	binary.LittleEndian.PutUint32(le[2:], rootSector)
	binary.BigEndian.PutUint32(be[2:], rootSector)
	binary.LittleEndian.PutUint16(le[6:], 1)
	binary.BigEndian.PutUint16(be[6:], 1)

	copy(img[rootSector*sector:], root.Bytes())
	return append(img, data.Bytes()...), nil
}

func bothEndian32(b []byte, v int) {
	binary.LittleEndian.PutUint32(b, uint32(v))
	binary.BigEndian.PutUint32(b[4:], uint32(v))
}

func bothEndian16(b []byte, v int) {
	binary.LittleEndian.PutUint16(b, uint16(v))
	binary.BigEndian.PutUint16(b[2:], uint16(v))
}
