package extract

import (
	"fmt"
	"strings"
)

// Surface properties are stored as tokens: MurmurHash2 of the lowercased name,
// seed 0x31415926. The names live in the game's surfaceproperties, not in the
// map, so a token is named by hashing the names we know; the rest print as hex.
//
// [SOURCE: ValveResourceFormat 6cb4c32 Utils/StringToken.cs, 2026-12-03]
func stringToken(s string) uint32 {
	b := []byte(strings.ToLower(s))
	const m = 0x5bd1e995
	h := uint32(0x31415926) ^ uint32(len(b))
	i := 0
	for ; i+4 <= len(b); i += 4 {
		k := uint32(b[i]) | uint32(b[i+1])<<8 | uint32(b[i+2])<<16 | uint32(b[i+3])<<24
		k *= m
		k ^= k >> 24
		k *= m
		h = h*m ^ k
	}
	switch len(b) - i {
	case 3:
		h ^= uint32(b[i+2]) << 16
		fallthrough
	case 2:
		h ^= uint32(b[i+1]) << 8
		fallthrough
	case 1:
		h ^= uint32(b[i])
		h *= m
	}
	h ^= h >> 13
	h *= m
	h ^= h >> 15
	return h
}

var knownSurfaces = func() map[uint32]string {
	out := map[uint32]string{}
	for _, s := range strings.Fields(`default concrete wood wood_panel wood_plank wood_crate wood_solid
		wood_dense wood_basket wood_tree glass glass_breakable chainlink metal solidmetal metalpanel
		metalrailing metalvent metalvehicle metalgrate metal_grate metal_sand_barrel metal_dumpster
		rubbertire computer plastic pottery tile sand gravel dirt rock carpet grass mud water brick
		plaster cardboard paper cloth rubber foliage stone`) {
		out[stringToken(s)] = s
	}
	return out
}()

func surfaceName(h uint32) string {
	if s, ok := knownSurfaces[h]; ok {
		return s
	}
	return fmt.Sprintf("%08x", h)
}
