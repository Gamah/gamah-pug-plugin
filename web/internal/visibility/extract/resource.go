package extract

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// [SOURCE: ValveResourceFormat 6cb4c32 Resource/Resource.cs, 2026-12-03]
// u32 file size, u16 header version (12), u16 version, u32 block-table offset
// (relative to itself), u32 block count; each block is a FourCC, a u32 offset
// relative to the offset field, and a u32 size.
const resourceHeaderVersion = 12

// ResourceBlock returns the bytes of the first block with the given FourCC.
func ResourceBlock(res []byte, fourcc string) ([]byte, error) {
	le := binary.LittleEndian
	if len(res) < 16 || le.Uint16(res[4:]) != resourceHeaderVersion {
		return nil, errors.New("resource: not a compiled Source 2 resource")
	}
	table := 8 + int(le.Uint32(res[8:]))
	n := int(le.Uint32(res[12:]))
	for i := 0; i < n; i++ {
		p := table + 12*i
		if p+12 > len(res) {
			break
		}
		if string(res[p:p+4]) != fourcc {
			continue
		}
		off := p + 4 + int(le.Uint32(res[p+4:]))
		size := int(le.Uint32(res[p+8:]))
		if off+size > len(res) {
			return nil, fmt.Errorf("resource: block %s runs past the end", fourcc)
		}
		return res[off : off+size], nil
	}
	return nil, fmt.Errorf("resource: no %s block", fourcc)
}
