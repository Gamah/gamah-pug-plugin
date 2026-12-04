package extract

import (
	"encoding/binary"
	"fmt"
	"math"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// Filter decides which collision counts as a sight blocker.
type Filter struct {
	// A shape whose collision attribute carries any of these InteractAs tags is dropped.
	DropTags []string
	// A shape whose surface property is one of these is dropped.
	DropSurfaces []string
}

// DefaultFilter drops what a player can see through, or that is not there for
// sight at all:
//   - playerclip/npcclip, csgo_grenadeclip: invisible clip brushes
//   - sky: the skybox shell
//   - passbullets: thin see-through detail the game lets bullets through
//   - surface "glass" and "chainlink": windows and fences
//
// awpy-data drops material names containing playerclip, grenadeclip, sky,
// passbullets, glass and window; chainlink is ours, since a fence does not
// hide a player. Grates, vents and railings are kept: they are real geometry,
// and a ray through their hull is blocked, so they are pessimistic.
var DefaultFilter = Filter{
	DropTags:     []string{"playerclip", "npcclip", "csgo_grenadeclip", "grenadeclip", "sky", "passbullets"},
	DropSurfaces: []string{"glass", "chainlink"},
}

// Group is one collision attribute x surface property bucket, for reporting.
type Group struct {
	Tags    string
	Group   string
	Surface string
	Tris    int
	Dropped bool
}

// Result is the extracted triangle soup, in Hammer units, Z-up.
type Result struct {
	Tris    [][3][3]float32
	Groups  []Group
	Skipped map[string]int // shapes not triangulated: spheres, capsules
}

// FromVPK reads maps/<map>/world_physics.vmdl_c out of a map vpk, or out of a workshop item, which
// carries its map as a nested maps/<map>.vpk. mapName may be empty for a workshop item, which then
// names the map itself; the name it used is returned, and it is the name the engine and its demos
// give the map, which need not be the item's or the pool's.
func FromVPK(vpkPath, mapName string, f Filter) (*Result, string, error) {
	v, err := OpenVPK(vpkPath)
	if err != nil {
		return nil, "", err
	}
	defer v.Close()
	direct := mapName
	if direct == "" { // an official map's vpk is named for the map
		direct = strings.TrimSuffix(path.Base(filepath.ToSlash(vpkPath)), ".vpk")
	}
	if res, err := v.ReadFile(physPath(direct)); err == nil {
		r, err := FromResource(res, f)
		return r, direct, err
	}
	type cand struct {
		name string
		res  []byte
	}
	var found []cand
	for _, n := range v.Names() {
		dir, file := path.Split(n)
		name, ok := strings.CutSuffix(file, ".vpk")
		if dir != "maps/" || !ok || (mapName != "" && name != mapName) {
			continue
		}
		inner, err := v.ReadFile(n)
		if err != nil {
			return nil, "", err
		}
		iv, err := OpenVPKBytes(inner)
		if err != nil {
			return nil, "", fmt.Errorf("%s: %w", n, err)
		}
		res, err := iv.ReadFile(physPath(name))
		if err != nil {
			continue // a skybox prefab: no world physics of its own
		}
		// An item can also carry the map's physics loose, beside the nested vpk, and the two copies
		// can differ: Agency's nested copy calls its walls glass, its loose copy does not, and with
		// glass dropped only the loose copy agrees with its demos. So the loose copy wins.
		// [SOURCE: gpp-viscompare on a pug demo, workshop item 3339983232, 2026-12-04]
		if loose, err := v.ReadFile(physPath(name)); err == nil {
			res = loose
		}
		found = append(found, cand{name, res})
	}
	switch len(found) {
	case 0:
		if mapName == "" {
			return nil, "", fmt.Errorf("%s: no map with world physics in it", vpkPath)
		}
		return nil, "", fmt.Errorf("%s: %s not found", vpkPath, physPath(mapName))
	case 1:
		r, err := FromResource(found[0].res, f)
		return r, found[0].name, err
	}
	names := make([]string, len(found))
	for i, c := range found {
		names[i] = c.name
	}
	sort.Strings(names)
	return nil, "", fmt.Errorf("%s: several maps (%s); pick one with -map", vpkPath, strings.Join(names, ", "))
}

func physPath(mapName string) string { return path.Join("maps", mapName, "world_physics.vmdl_c") }

// FromResource reads a compiled model's embedded physics (its PHYS block).
//
// [SOURCE: ValveResourceFormat 6cb4c32 PhysAggregateData.cs, RubikonPhysics/*,
// IO/Gltf/GltfModelExporter.Physics.cs, 2026-12-03]
func FromResource(res []byte, f Filter) (*Result, error) {
	blk, err := ResourceBlock(res, "PHYS")
	if err != nil {
		return nil, err
	}
	v, err := ParseKV3(blk)
	if err != nil {
		return nil, err
	}
	root, ok := v.(*Object)
	if !ok {
		return nil, fmt.Errorf("phys: root is %T", v)
	}

	var surfaces []string
	if hs, ok := root.Get("m_surfacePropertyHashes").([]int32); ok {
		for _, h := range hs {
			surfaces = append(surfaces, surfaceName(uint32(h)))
		}
	}
	type attr struct{ tags, group string }
	var attrs []attr
	for _, a := range root.Arr("m_collisionAttributes") {
		o, _ := a.(*Object)
		var tags []string
		for _, t := range o.Arr("m_InteractAsStrings") {
			if s, ok := t.(string); ok {
				tags = append(tags, strings.ToLower(s))
			}
		}
		attrs = append(attrs, attr{strings.Join(tags, ","), o.Str("m_CollisionGroupString")})
	}
	drop := func(ai, si int) bool {
		if ai >= 0 && ai < len(attrs) {
			for _, t := range strings.Split(attrs[ai].tags, ",") {
				for _, d := range f.DropTags {
					if t == d {
						return true
					}
				}
			}
		}
		if si >= 0 && si < len(surfaces) {
			for _, d := range f.DropSurfaces {
				if strings.EqualFold(surfaces[si], d) {
					return true
				}
			}
		}
		return false
	}

	out := &Result{Skipped: map[string]int{}}
	groups := map[[2]int]*Group{}
	add := func(ai, si int, tris [][3][3]float32) {
		k := [2]int{ai, si}
		g := groups[k]
		if g == nil {
			g = &Group{Dropped: drop(ai, si)}
			if ai >= 0 && ai < len(attrs) {
				g.Tags, g.Group = attrs[ai].tags, attrs[ai].group
			}
			if si >= 0 && si < len(surfaces) {
				g.Surface = surfaces[si]
			}
			groups[k] = g
		}
		g.Tris += len(tris)
		if !g.Dropped {
			out.Tris = append(out.Tris, tris...)
		}
	}

	poses := bindPoses(root)
	for pi, p := range root.Arr("m_parts") {
		part, _ := p.(*Object)
		shape := part.Obj("m_rnShape")
		pose := identity
		if pi < len(poses) {
			pose = poses[pi]
		}
		if err := walkShape(shape, pose, -1, -1, add, out.Skipped); err != nil {
			return nil, err
		}
	}

	for _, g := range groups {
		out.Groups = append(out.Groups, *g)
	}
	sort.Slice(out.Groups, func(i, j int) bool { return out.Groups[i].Tris > out.Groups[j].Tris })
	return out, nil
}

type mat34 [12]float32 // row-major 3x4

var identity = mat34{1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0}

func (m mat34) apply(v [3]float32) [3]float32 {
	return [3]float32{
		m[0]*v[0] + m[1]*v[1] + m[2]*v[2] + m[3],
		m[4]*v[0] + m[5]*v[1] + m[6]*v[2] + m[7],
		m[8]*v[0] + m[9]*v[1] + m[10]*v[2] + m[11],
	}
}

// m_bindPose entries are 3x4 matrices of floats (VRF ToMatrix4x4 reads rows of
// four). A world_physics model has none, so this is only exercised by props.
func bindPoses(root *Object) []mat34 {
	var out []mat34
	for _, b := range root.Arr("m_bindPose") {
		var m mat34
		switch x := b.(type) {
		case []float32:
			for i := 0; i < 12 && i < len(x); i++ {
				m[i] = x[i]
			}
		case []float64:
			for i := 0; i < 12 && i < len(x); i++ {
				m[i] = float32(x[i])
			}
		default:
			m = identity
		}
		out = append(out, m)
	}
	return out
}

type addFn func(attr, surf int, tris [][3][3]float32)

// walkShape triangulates the hulls and meshes of a shape, recursing into
// compounds, whose children inherit the compound descriptor's indices.
func walkShape(shape *Object, pose mat34, inheritAttr, inheritSurf int, add addFn, skipped map[string]int) error {
	idx := func(d *Object) (int, int) {
		if inheritAttr >= 0 {
			return inheritAttr, inheritSurf
		}
		return int(d.Int("m_nCollisionAttributeIndex")), int(d.Int("m_nSurfacePropertyIndex"))
	}
	for _, key := range []string{"m_spheres", "m_capsules"} {
		skipped[key] += len(shape.Arr(key))
	}
	for _, h := range shape.Arr("m_hulls") {
		d, _ := h.(*Object)
		hull := d.Obj("m_Hull")
		if hull == nil { // compound children are the shapes themselves
			hull = d
		}
		tris, err := hullTris(hull, pose)
		if err != nil {
			return err
		}
		a, s := idx(d)
		add(a, s, tris)
	}
	for _, m := range shape.Arr("m_meshes") {
		d, _ := m.(*Object)
		mesh := d.Obj("m_Mesh")
		if mesh == nil {
			mesh = d
		}
		tris, err := meshTris(mesh, pose)
		if err != nil {
			return err
		}
		a, s := idx(d)
		add(a, s, tris)
	}
	for _, c := range shape.Arr("m_compounds") {
		d, _ := c.(*Object)
		a, s := idx(d)
		comp := d.Obj("m_Compound")
		sub := &Object{Keys: []string{"m_hulls", "m_meshes", "m_spheres", "m_capsules"},
			Vals: []any{comp.Get("m_Hulls"), comp.Get("m_Meshes"), comp.Get("m_Spheres"), comp.Get("m_Capsules")}}
		if err := walkShape(sub, pose, a, s, add, skipped); err != nil {
			return err
		}
	}
	return nil
}

func vec3s(b []byte) [][3]float32 {
	out := make([][3]float32, len(b)/12)
	for i := range out {
		for j := 0; j < 3; j++ {
			out[i][j] = math.Float32frombits(binary.LittleEndian.Uint32(b[12*i+4*j:]))
		}
	}
	return out
}

// A hull is a half-edge polytope: half-edges are 4 bytes (next, twin, origin,
// face), faces 1 byte (first half-edge). Faces are fanned from their first
// edge's origin. Since late 2023 positions are in m_VertexPositions and
// m_Vertices holds indices; before that m_Vertices holds the positions.
func hullTris(h *Object, pose mat34) ([][3][3]float32, error) {
	posBytes := h.Bytes("m_VertexPositions")
	if h.Get("m_VertexPositions") == nil {
		posBytes = h.Bytes("m_Vertices")
	}
	verts := vec3s(posBytes)
	edges := h.Bytes("m_Edges")
	faces := h.Bytes("m_Faces")
	if verts == nil || edges == nil || faces == nil {
		return nil, fmt.Errorf("phys: hull without blob vertices/edges/faces")
	}
	for i := range verts {
		verts[i] = pose.apply(verts[i])
	}
	ne := len(edges) / 4
	var out [][3][3]float32
	for _, start := range faces {
		s := int(start)
		if s >= ne {
			return nil, fmt.Errorf("phys: hull face edge %d of %d", s, ne)
		}
		e := int(edges[4*s])
		for n := 0; e != s && n < ne; n++ {
			next := int(edges[4*e])
			if next == s {
				break
			}
			a, b, c := edges[4*s+2], edges[4*e+2], edges[4*next+2]
			out = append(out, [3][3]float32{verts[a], verts[b], verts[c]})
			e = next
		}
	}
	return out, nil
}

// A mesh shape: m_Vertices is float3 positions, m_Triangles int32 x3.
func meshTris(m *Object, pose mat34) ([][3][3]float32, error) {
	verts := vec3s(m.Bytes("m_Vertices"))
	tb := m.Bytes("m_Triangles")
	if verts == nil || tb == nil {
		return nil, fmt.Errorf("phys: mesh without blob vertices/triangles")
	}
	for i := range verts {
		verts[i] = pose.apply(verts[i])
	}
	out := make([][3][3]float32, len(tb)/12)
	for i := range out {
		for j := 0; j < 3; j++ {
			k := int(binary.LittleEndian.Uint32(tb[12*i+4*j:]))
			if k >= len(verts) {
				return nil, fmt.Errorf("phys: mesh index %d of %d", k, len(verts))
			}
			out[i][j] = verts[k]
		}
	}
	return out, nil
}
