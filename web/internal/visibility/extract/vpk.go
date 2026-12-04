// Package extract pulls a map's collision mesh out of its CS2 map vpk.
//
// The pipeline mirrors awpy-data (MIT, github.com/pnxenopoulos/awpy-data,
// scripts/extract_assets.py and process_geometry.py), which exports
// maps/<map>/world_physics.vmdl_c through Source2Viewer-CLI and filters the
// triangles by collision group. This package reads the same resource directly,
// with the formats re-derived from ValveResourceFormat and ValvePak (MIT).
package extract

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// [SOURCE: ValvePak c3add49 Package.Read.cs, 2026-12-03]
const (
	vpkMagic        = 0x55AA1234
	vpkDirArchive   = 0x7FFF // entry data lives in this file, after the tree
	vpkEntryMetaLen = 18
)

// VPK is a v1/v2 package. An official map vpk keeps everything in one file; a workshop item may be
// split into a <name>_dir.vpk tree and numbered <name>_NNN.vpk chunk archives beside it.
type VPK struct {
	r       io.ReaderAt
	closers []io.Closer
	dataOff int64
	entries map[string]vpkEntry
	chunk   func(i uint16) (io.ReaderAt, error) // nil: a package with no chunk archives
	chunks  map[uint16]io.ReaderAt
}

type vpkEntry struct {
	preload []byte
	archive uint16
	offset  uint32
	length  uint32
}

// OpenVPK reads the directory tree of a vpk.
func OpenVPK(path string) (*VPK, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	v, err := readVPK(f, st.Size())
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	v.closers = append(v.closers, f)
	if base, ok := strings.CutSuffix(path, "_dir.vpk"); ok {
		v.chunk = func(i uint16) (io.ReaderAt, error) {
			c, err := os.Open(fmt.Sprintf("%s_%03d.vpk", base, i))
			if err != nil {
				return nil, err
			}
			v.closers = append(v.closers, c)
			return c, nil
		}
	}
	return v, nil
}

// OpenVPKBytes reads a package held in memory, such as the map vpk a workshop item carries inside its
// own.
func OpenVPKBytes(b []byte) (*VPK, error) {
	return readVPK(bytes.NewReader(b), int64(len(b)))
}

func readVPK(ra io.ReaderAt, size int64) (*VPK, error) {
	f := io.NewSectionReader(ra, 0, size)
	var hdr [3]uint32
	if err := binary.Read(f, binary.LittleEndian, &hdr); err != nil {
		return nil, err
	}
	if hdr[0] != vpkMagic {
		return nil, errors.New("not a vpk")
	}
	headerLen := int64(12)
	switch hdr[1] {
	case 1:
	case 2:
		headerLen += 16
		if _, err := f.Seek(headerLen, io.SeekStart); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("vpk version %d", hdr[1])
	}
	tree := make([]byte, hdr[2])
	if _, err := io.ReadFull(f, tree); err != nil {
		return nil, err
	}
	v := &VPK{r: ra, chunks: map[uint16]io.ReaderAt{}, dataOff: headerLen + int64(hdr[2]), entries: map[string]vpkEntry{}}
	p := 0
	cstr := func() (string, error) {
		i := bytes.IndexByte(tree[p:], 0)
		if i < 0 {
			return "", errors.New("vpk tree: unterminated string")
		}
		s := string(tree[p : p+i])
		p += i + 1
		return s, nil
	}
	for {
		ext, err := cstr()
		if err != nil || ext == "" {
			return v, err
		}
		for {
			dir, err := cstr()
			if err != nil {
				return nil, err
			}
			if dir == "" {
				break
			}
			for {
				name, err := cstr()
				if err != nil {
					return nil, err
				}
				if name == "" {
					break
				}
				if len(tree)-p < vpkEntryMetaLen {
					return nil, errors.New("vpk tree: truncated entry")
				}
				m := tree[p : p+vpkEntryMetaLen]
				p += vpkEntryMetaLen
				if binary.LittleEndian.Uint16(m[16:]) != 0xFFFF {
					return nil, errors.New("vpk tree: bad terminator")
				}
				e := vpkEntry{
					archive: binary.LittleEndian.Uint16(m[6:]),
					offset:  binary.LittleEndian.Uint32(m[8:]),
					length:  binary.LittleEndian.Uint32(m[12:]),
				}
				if n := int(binary.LittleEndian.Uint16(m[4:])); n > 0 {
					if len(tree)-p < n {
						return nil, errors.New("vpk tree: truncated preload")
					}
					e.preload = tree[p : p+n]
					p += n
				}
				v.entries[joinVPKPath(dir, name, ext)] = e
			}
		}
	}
}

// A blank directory or extension is stored as a single space.
func joinVPKPath(dir, name, ext string) string {
	s := name
	if ext != " " {
		s += "." + ext
	}
	if dir != " " {
		s = dir + "/" + s
	}
	return s
}

// Names lists every file in the package.
func (v *VPK) Names() []string {
	out := make([]string, 0, len(v.entries))
	for k := range v.entries {
		out = append(out, k)
	}
	return out
}

// ReadFile returns one file's bytes.
func (v *VPK) ReadFile(name string) ([]byte, error) {
	e, ok := v.entries[name]
	if !ok {
		return nil, fmt.Errorf("vpk: %s not found", name)
	}
	out := make([]byte, len(e.preload)+int(e.length))
	copy(out, e.preload)
	if e.length == 0 {
		return out, nil
	}
	r, off := v.r, v.dataOff+int64(e.offset)
	if e.archive != vpkDirArchive {
		if v.chunk == nil {
			return nil, fmt.Errorf("vpk: %s is in chunk archive %d, and this package has none", name, e.archive)
		}
		if r = v.chunks[e.archive]; r == nil {
			c, err := v.chunk(e.archive)
			if err != nil {
				return nil, err
			}
			v.chunks[e.archive], r = c, c
		}
		off = int64(e.offset) // a chunk archive is raw file data from its first byte
	}
	if _, err := r.ReadAt(out[len(e.preload):], off); err != nil {
		return nil, err
	}
	return out, nil
}

// Close releases the files.
func (v *VPK) Close() error {
	var first error
	for _, c := range v.closers {
		if err := c.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}
