// Package visibility answers line-of-sight questions against a map's static
// collision mesh. It knows nothing about demos: points in, bool out.
//
// The mesh file is awpy's AWMH v1 layout (github.com/pnxenopoulos/awpy, MIT),
// so a mesh from awpy-data loads here and one from gpp-mesh loads in awpy:
//
//	magic "AWMH", u32 version 1, u32 vertex count, u32 triangle count,
//	vertices as 3 x f32 each, triangles as 3 x u32 vertex indices; little-endian.
//
// [SOURCE: awpy-data f8a79eb scripts/process_geometry.py, awpy 3.3.1 geometry.rs, 2026-12-03]
package visibility

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
)

// Vec is a point in Hammer units, Z-up, the frame demo positions use.
type Vec = [3]float64

const (
	meshMagic   = "AWMH"
	meshVersion = 1
)

// Load reads a mesh file and builds its BVH.
func Load(path string) (*Mesh, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	tris, err := read(bufio.NewReader(f))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return New(tris), nil
}

func read(r io.Reader) ([][3][3]float32, error) {
	var hdr [16]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	le := binary.LittleEndian
	if string(hdr[:4]) != meshMagic || le.Uint32(hdr[4:]) != meshVersion {
		return nil, errors.New("not an AWMH v1 mesh")
	}
	nv, nt := le.Uint32(hdr[8:]), le.Uint32(hdr[12:])
	if nv > 1<<28 || nt > 1<<28 {
		return nil, errors.New("mesh counts out of range")
	}
	vb := make([]byte, 12*int(nv))
	if _, err := io.ReadFull(r, vb); err != nil {
		return nil, err
	}
	tb := make([]byte, 12*int(nt))
	if _, err := io.ReadFull(r, tb); err != nil {
		return nil, err
	}
	vert := func(i uint32) [3]float32 {
		p := vb[12*i:]
		return [3]float32{
			math.Float32frombits(le.Uint32(p)),
			math.Float32frombits(le.Uint32(p[4:])),
			math.Float32frombits(le.Uint32(p[8:])),
		}
	}
	tris := make([][3][3]float32, nt)
	for i := range tris {
		for j := 0; j < 3; j++ {
			k := le.Uint32(tb[12*i+4*j:])
			if k >= nv {
				return nil, errors.New("triangle index out of range")
			}
			tris[i][j] = vert(k)
		}
	}
	return tris, nil
}

// Write stores a triangle soup as a mesh file, welding identical vertices.
func Write(path string, tris [][3][3]float32) error {
	index := map[[3]float32]uint32{}
	var verts [][3]float32
	idx := make([]uint32, 0, 3*len(tris))
	for _, t := range tris {
		for _, v := range t {
			k, ok := index[v]
			if !ok {
				k = uint32(len(verts))
				index[v] = k
				verts = append(verts, v)
			}
			idx = append(idx, k)
		}
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	le := binary.LittleEndian
	buf := make([]byte, 0, 16)
	buf = append(buf, meshMagic...)
	buf = le.AppendUint32(buf, meshVersion)
	buf = le.AppendUint32(buf, uint32(len(verts)))
	buf = le.AppendUint32(buf, uint32(len(tris)))
	w.Write(buf)
	for _, v := range verts {
		for _, c := range v {
			w.Write(le.AppendUint32(buf[:0], math.Float32bits(c)))
		}
	}
	for _, k := range idx {
		w.Write(le.AppendUint32(buf[:0], k))
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
