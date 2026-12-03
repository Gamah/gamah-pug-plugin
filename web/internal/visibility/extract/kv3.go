package extract

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/klauspost/compress/zstd"
	"github.com/pierrec/lz4/v4"
)

// Binary KeyValues3, versions 2 to 5, decoded into plain Go values:
// *Object, []any, packed typed slices ([]float32, []int32, []byte, ...),
// scalars, string, []byte for binary blobs, and nil.
//
// [SOURCE: ValveResourceFormat 6cb4c32 Resource/ResourceTypes/BinaryKV3.cs, 2026-12-03]

const kv3Trailer = 0xFFEEDD00

// Object is a KV3 object in member order.
type Object struct {
	Keys []string
	Vals []any
}

// Get returns a member's value, or nil.
func (o *Object) Get(name string) any {
	if o == nil {
		return nil
	}
	for i, k := range o.Keys {
		if k == name {
			return o.Vals[i]
		}
	}
	return nil
}

// Obj returns a member that is an object, or nil.
func (o *Object) Obj(name string) *Object {
	v, _ := o.Get(name).(*Object)
	return v
}

// Arr returns a member that is a generic array, or nil.
func (o *Object) Arr(name string) []any {
	v, _ := o.Get(name).([]any)
	return v
}

// Bytes returns a blob or packed byte array member, or nil.
func (o *Object) Bytes(name string) []byte {
	v, _ := o.Get(name).([]byte)
	return v
}

// Int returns a numeric member as int64.
func (o *Object) Int(name string) int64 {
	switch v := o.Get(name).(type) {
	case int64:
		return v
	case uint64:
		return int64(v)
	case int32:
		return int64(v)
	case uint32:
		return int64(v)
	case int16:
		return int64(v)
	case uint16:
		return int64(v)
	case int8:
		return int64(v)
	case uint8:
		return int64(v)
	case float64:
		return int64(v)
	case float32:
		return int64(v)
	}
	return 0
}

// Str returns a string member, or "".
func (o *Object) Str(name string) string {
	v, _ := o.Get(name).(string)
	return v
}

type kv3Lanes struct{ b1, b2, b4, b8 []byte }

type kv3Ctx struct {
	version int
	types   []byte
	objLens []byte
	blobs   [][]byte
	next    int
	strs    []string
	main    *kv3Lanes
	aux     *kv3Lanes
}

type rd struct {
	b []byte
	p int
}

func (r *rd) u16() uint16 { v := binary.LittleEndian.Uint16(r.b[r.p:]); r.p += 2; return v }
func (r *rd) u32() uint32 { v := binary.LittleEndian.Uint32(r.b[r.p:]); r.p += 4; return v }
func (r *rd) i32() int    { return int(int32(r.u32())) }
func (r *rd) take(n int) ([]byte, error) {
	if n < 0 || r.p+n > len(r.b) {
		return nil, errors.New("kv3: read past end of block")
	}
	v := r.b[r.p : r.p+n]
	r.p += n
	return v, nil
}

// ParseKV3 decodes one binary KV3 block.
func ParseKV3(block []byte) (val any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("kv3: malformed block: %v", r)
		}
	}()
	r := &rd{b: block}
	magic := r.u32()
	if magic&0xFFFFFF00 != 0x4B563300 {
		return nil, fmt.Errorf("kv3: magic %08x not supported", magic)
	}
	version := int(magic & 0xFF)
	if version < 2 || version > 5 {
		return nil, fmt.Errorf("kv3: version %d not supported", version)
	}
	r.p += 16 // format GUID
	compression := r.u32()
	if dict := r.u16(); dict != 0 {
		return nil, errors.New("kv3: compression dictionary not supported")
	}
	frameSize := int(r.u16())
	var h struct {
		b1, b2, b4, b8, types, uncTotal, cmpTotal, blocks, blobBytes int
		unc1, cmp1, unc2, cmp2, b1b, b2b, b4b, b8b, objs2            int
	}
	h.b1, h.b4, h.b8, h.types = r.i32(), r.i32(), r.i32(), r.i32()
	r.p += 4 // object and array counts, u16 each
	h.uncTotal, h.cmpTotal, h.blocks, h.blobBytes = r.i32(), r.i32(), r.i32(), r.i32()
	if version >= 4 {
		h.b2 = r.i32()
		r.p += 4 // size of the lz4 block-size list
	}
	if version >= 5 {
		h.unc1, h.cmp1, h.unc2, h.cmp2 = r.i32(), r.i32(), r.i32(), r.i32()
		h.b1b, h.b2b, h.b4b, h.b8b = r.i32(), r.i32(), r.i32(), r.i32()
		r.p += 4 // node count
		h.objs2 = r.i32()
		r.p += 8 // array and element counts
	} else {
		h.cmp1, h.unc1 = h.cmpTotal, h.uncTotal
	}

	decompress := func(n, compressed int) ([]byte, error) {
		src, err := r.take(compressed)
		if err != nil {
			return nil, err
		}
		switch compression {
		case 0:
			return src[:n], nil
		case 1:
			out := make([]byte, n)
			k, err := lz4.UncompressBlock(src, out)
			if err != nil || k != n {
				return nil, fmt.Errorf("kv3: lz4 (%d of %d): %v", k, n, err)
			}
			return out, nil
		case 2:
			d, _ := zstd.NewReader(nil, zstd.WithDecoderMaxMemory(1<<31))
			defer d.Close()
			out, err := d.DecodeAll(src, make([]byte, 0, n))
			if err != nil || len(out) != n {
				return nil, fmt.Errorf("kv3: zstd (%d of %d): %v", len(out), n, err)
			}
			return out, nil
		}
		return nil, fmt.Errorf("kv3: compression %d not supported", compression)
	}

	c := &kv3Ctx{version: version}
	align := func(off, a int) int { return (off + a - 1) / a * a }
	lanes := func(buf []byte, off int, n1, n2, n4, n8 int, alignEmpty bool) (*kv3Lanes, int) {
		l := &kv3Lanes{}
		l.b1 = buf[off : off+n1]
		off += n1
		if n2 > 0 {
			off = align(off, 2)
			l.b2 = buf[off : off+2*n2]
			off += 2 * n2
		}
		if n4 > 0 {
			off = align(off, 4)
			l.b4 = buf[off : off+4*n4]
			off += 4 * n4
		}
		if n8 > 0 {
			off = align(off, 8)
			l.b8 = buf[off : off+8*n8]
			off += 8 * n8
		} else if alignEmpty {
			off = align(off, 8)
		}
		return l, off
	}

	// Pre-v5 zstd keeps the buffer and the blobs in consecutive frames under one size.
	dec1 := h.unc1
	if version < 5 && compression == 2 {
		dec1 += h.blobBytes
	}
	if compression == 0 {
		h.cmp1 = dec1
	}
	buf1, err := decompress(dec1, h.cmp1)
	if err != nil {
		return nil, err
	}
	l1, off := lanes(buf1, 0, h.b1, h.b2, h.b4, h.b8, version < 5)
	nstr := int(binary.LittleEndian.Uint32(l1.b4))
	l1.b4 = l1.b4[4:]
	c.strs = make([]string, nstr)
	c.aux = l1
	var blobSizes []byte
	if version >= 5 {
		l1.b1 = readStrings(l1.b1, c.strs)
		if compression == 0 {
			h.cmp2 = h.unc2
		}
		buf2, err := decompress(h.unc2, h.cmp2)
		if err != nil {
			return nil, err
		}
		end := 4 * h.objs2
		c.objLens = buf2[:end]
		l2, off2 := lanes(buf2, end, h.b1b, h.b2b, h.b4b, h.b8b, false)
		// lanes() aligns relative to buf2's start, as VRF does.
		c.main = l2
		c.types = buf2[off2 : off2+h.types]
		off2 += h.types
		blobSizes = buf2[off2:]
	} else {
		c.main = l1
		rest := buf1[off:h.unc1]
		after := readStrings(rest, c.strs)
		consumed := len(rest) - len(after)
		tl := h.types - consumed
		c.types = after[:tl]
		blobSizes = after[tl:]
	}

	if h.blocks == 0 {
		if binary.LittleEndian.Uint32(blobSizes) != kv3Trailer {
			return nil, errors.New("kv3: bad trailer")
		}
	} else {
		lens := make([]int, h.blocks)
		for i := range lens {
			lens[i] = int(binary.LittleEndian.Uint32(blobSizes[4*i:]))
		}
		blobSizes = blobSizes[4*h.blocks:]
		if binary.LittleEndian.Uint32(blobSizes) != kv3Trailer {
			return nil, errors.New("kv3: bad blob-size trailer")
		}
		blobSizes = blobSizes[4:]
		var all []byte
		switch {
		case compression == 0:
			all, err = r.take(h.blobBytes)
		case compression == 2 && version < 5:
			all = buf1[h.unc1 : h.unc1+h.blobBytes]
		case compression == 2:
			all, err = decompress(h.blobBytes, h.cmpTotal-h.cmp1-h.cmp2)
		case compression == 1:
			// Frames of up to frameSize bytes, chained: each may reference
			// the previous 64 KiB of decoded output.
			all = make([]byte, h.blobBytes)
			pos := 0
			for _, n := range lens {
				end := pos + n
				for pos < end {
					cl := int(binary.LittleEndian.Uint16(blobSizes))
					blobSizes = blobSizes[2:]
					src, err := r.take(cl)
					if err != nil {
						return nil, err
					}
					lim := min(end, pos+frameSize)
					k, err := lz4.UncompressBlockWithDict(src, all[pos:lim], all[max(0, pos-65536):pos])
					if err != nil || k < 1 {
						return nil, fmt.Errorf("kv3: lz4 blob frame: %v", err)
					}
					pos += k
				}
			}
		}
		if err != nil {
			return nil, err
		}
		p := 0
		c.blobs = make([][]byte, h.blocks)
		for i, n := range lens {
			c.blobs[i] = all[p : p+n]
			p += n
		}
		if t := r.u32(); t != kv3Trailer {
			return nil, fmt.Errorf("kv3: bad blob trailer %08x", t)
		}
	}

	t := c.readType()
	return c.value(t, c.main), nil
}

func readStrings(b []byte, out []string) []byte {
	for i := range out {
		j := 0
		for b[j] != 0 {
			j++
		}
		out[i] = string(b[:j])
		b = b[j+1:]
	}
	return b
}

const (
	kvNull = 1 + iota
	kvBool
	kvInt64
	kvUint64
	kvDouble
	kvString
	kvBlob
	kvArray
	kvObject
	kvArrayTyped
	kvInt32
	kvUint32
	kvTrue
	kvFalse
	kvInt64Zero
	kvInt64One
	kvDoubleZero
	kvDoubleOne
	kvFloat
	kvInt16
	kvUint16
	kvInt8
	kvUint8
	kvArrayByteLen
	kvArrayAux
	kvUint32Zero
	kvUint32One
)

func (c *kv3Ctx) readType() byte {
	t := c.types[0]
	c.types = c.types[1:]
	if c.version >= 3 {
		if t&0x80 != 0 {
			c.types = c.types[1:] // flag byte
		}
		if t&0x40 != 0 {
			c.types = c.types[1:]
		}
		return t & 0x3F
	}
	if t&0x80 != 0 {
		c.types = c.types[1:]
	}
	return t & 0x7F
}

func take(lane *[]byte, n int) []byte {
	v := (*lane)[:n]
	*lane = (*lane)[n:]
	return v
}

func (c *kv3Ctx) str(id int32) string {
	if id >= 0 && int(id) < len(c.strs) {
		return c.strs[id]
	}
	return ""
}

func (c *kv3Ctx) value(t byte, l *kv3Lanes) any {
	le := binary.LittleEndian
	m := c.main
	switch t {
	case kvNull:
		return nil
	case kvTrue:
		return true
	case kvFalse:
		return false
	case kvInt64Zero:
		return int64(0)
	case kvInt64One:
		return int64(1)
	case kvDoubleZero:
		return 0.0
	case kvDoubleOne:
		return 1.0
	case kvUint32Zero:
		return uint32(0)
	case kvUint32One:
		return uint32(1)
	case kvBool:
		return take(&l.b1, 1)[0] != 0
	case kvInt8:
		return int8(take(&l.b1, 1)[0])
	case kvUint8:
		return take(&l.b1, 1)[0]
	case kvInt16:
		return int16(le.Uint16(take(&l.b2, 2)))
	case kvUint16:
		return le.Uint16(take(&l.b2, 2))
	case kvInt32:
		return int32(le.Uint32(take(&l.b4, 4)))
	case kvUint32:
		return le.Uint32(take(&l.b4, 4))
	case kvFloat:
		return math.Float32frombits(le.Uint32(take(&l.b4, 4)))
	case kvInt64:
		return int64(le.Uint64(take(&l.b8, 8)))
	case kvUint64:
		return le.Uint64(take(&l.b8, 8))
	case kvDouble:
		return math.Float64frombits(le.Uint64(take(&l.b8, 8)))
	case kvString:
		return c.str(int32(le.Uint32(take(&m.b4, 4))))
	case kvBlob:
		b := c.blobs[c.next]
		c.next++
		return b
	case kvArray:
		n := int(int32(le.Uint32(take(&m.b4, 4))))
		out := make([]any, n)
		for i := range out {
			out[i] = c.value(c.readType(), m)
		}
		return out
	case kvArrayTyped, kvArrayByteLen, kvArrayAux:
		var n int
		if t == kvArrayTyped {
			n = int(int32(le.Uint32(take(&m.b4, 4))))
		} else {
			n = int(take(&m.b1, 1)[0])
		}
		sub := c.readType()
		el := m
		if t == kvArrayAux {
			el = c.aux
		}
		if p := packed(sub, el, n); p != nil {
			return p
		}
		out := make([]any, n)
		for i := range out {
			out[i] = c.value(sub, el)
		}
		return out
	case kvObject:
		var n int
		if c.version >= 5 {
			n = int(int32(le.Uint32(take(&c.objLens, 4))))
		} else {
			n = int(int32(le.Uint32(take(&m.b4, 4))))
		}
		o := &Object{Keys: make([]string, n), Vals: make([]any, n)}
		for i := 0; i < n; i++ {
			st := c.readType()
			o.Keys[i] = c.str(int32(le.Uint32(take(&m.b4, 4))))
			o.Vals[i] = c.value(st, m)
		}
		return o
	}
	panic(fmt.Sprintf("unknown kv3 type %d", t))
}

func packed(t byte, l *kv3Lanes, n int) any {
	le := binary.LittleEndian
	switch t {
	case kvUint8, kvBool:
		return append([]byte(nil), take(&l.b1, n)...)
	case kvInt8:
		b := take(&l.b1, n)
		out := make([]int8, n)
		for i := range out {
			out[i] = int8(b[i])
		}
		return out
	case kvInt16, kvUint16:
		b := take(&l.b2, 2*n)
		out := make([]int32, n)
		for i := range out {
			if t == kvInt16 {
				out[i] = int32(int16(le.Uint16(b[2*i:])))
			} else {
				out[i] = int32(le.Uint16(b[2*i:]))
			}
		}
		return out
	case kvInt32, kvUint32:
		b := take(&l.b4, 4*n)
		out := make([]int32, n)
		for i := range out {
			out[i] = int32(le.Uint32(b[4*i:]))
		}
		return out
	case kvFloat:
		b := take(&l.b4, 4*n)
		out := make([]float32, n)
		for i := range out {
			out[i] = math.Float32frombits(le.Uint32(b[4*i:]))
		}
		return out
	case kvInt64, kvUint64:
		b := take(&l.b8, 8*n)
		out := make([]int64, n)
		for i := range out {
			out[i] = int64(le.Uint64(b[8*i:]))
		}
		return out
	case kvDouble:
		b := take(&l.b8, 8*n)
		out := make([]float64, n)
		for i := range out {
			out[i] = math.Float64frombits(le.Uint64(b[8*i:]))
		}
		return out
	}
	return nil
}
