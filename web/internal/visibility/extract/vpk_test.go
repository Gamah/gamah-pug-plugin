package extract

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

type testEntry struct {
	dir, name, ext string
	data           []byte
	archive        uint16 // vpkDirArchive for inline data
}

// buildVPK writes a v2 package; entries with another archive index get their bytes in chunks[i].
func buildVPK(entries []testEntry) (dir []byte, chunks map[uint16][]byte) {
	le := binary.LittleEndian
	var tree, data bytes.Buffer
	chunks = map[uint16][]byte{}
	for _, e := range entries {
		tree.WriteString(e.ext + "\x00" + e.dir + "\x00" + e.name + "\x00")
		var m [vpkEntryMetaLen]byte
		le.PutUint16(m[6:], e.archive)
		le.PutUint32(m[12:], uint32(len(e.data)))
		if e.archive == vpkDirArchive {
			le.PutUint32(m[8:], uint32(data.Len()))
			data.Write(e.data)
		} else {
			le.PutUint32(m[8:], uint32(len(chunks[e.archive])))
			chunks[e.archive] = append(chunks[e.archive], e.data...)
		}
		le.PutUint16(m[16:], 0xFFFF)
		tree.Write(m[:])
		tree.WriteString("\x00\x00") // end of names, end of dirs
	}
	tree.WriteByte(0) // end of extensions
	var out bytes.Buffer
	for _, v := range []uint32{vpkMagic, 2, uint32(tree.Len()), uint32(data.Len()), 0, 0, 0} {
		binary.Write(&out, le, v)
	}
	out.Write(tree.Bytes())
	out.Write(data.Bytes())
	return out.Bytes(), chunks
}

func TestVPKReadsChunkArchivesAndNestedPackages(t *testing.T) {
	inner, _ := buildVPK([]testEntry{{"maps/de_x", "world_physics", "vmdl_c", []byte("PHYS"), vpkDirArchive}})
	sky, _ := buildVPK([]testEntry{{"maps/de_x_skybox", "other", "txt", []byte("no"), vpkDirArchive}})
	dir, chunks := buildVPK([]testEntry{
		{"maps", "de_x", "vpk", inner, 1},
		{"maps", "de_x_skybox", "vpk", sky, vpkDirArchive},
		{"maps/prefabs/de_x", "de_x_3dskybox", "vpk", sky, 0},
	})
	tmp := t.TempDir()
	os.WriteFile(filepath.Join(tmp, "123_dir.vpk"), dir, 0o644)
	for i, c := range chunks {
		os.WriteFile(filepath.Join(tmp, "123_"+[]string{"000", "001"}[i]+".vpk"), c, 0o644)
	}
	v, err := OpenVPK(filepath.Join(tmp, "123_dir.vpk"))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	got, err := v.ReadFile("maps/de_x.vpk")
	if err != nil || !bytes.Equal(got, inner) {
		t.Fatalf("chunked entry: %v", err)
	}
	iv, err := OpenVPKBytes(got)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := iv.ReadFile("maps/de_x/world_physics.vmdl_c"); err != nil || string(b) != "PHYS" {
		t.Fatalf("nested entry: %q %v", b, err)
	}

	// FromVPK picks the nested map that has world physics, and names it.
	_, name, err := FromVPK(filepath.Join(tmp, "123_dir.vpk"), "", DefaultFilter)
	if name != "de_x" {
		t.Fatalf("map name %q, err %v", name, err)
	}
}
