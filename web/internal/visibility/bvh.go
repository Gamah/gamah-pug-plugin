package visibility

import "math"

// Mesh is a triangle soup under a bounding volume hierarchy, built once and
// then safe for concurrent Visible calls.
type Mesh struct {
	nodes []node
	tris  []tri
}

// node is a flattened BVH node: an internal node's left child follows it and
// its right child is at `right`; a leaf holds tris[first:first+count].
type node struct {
	min, max     [3]float32
	right, first int32
	count        int32
}

// tri is stored as v0 and two edges, ready for Moller-Trumbore.
type tri struct{ v0, e1, e2 [3]float32 }

const (
	leafSize = 4
	maxDepth = 100 // bounds the traversal stack
	bins     = 16
	// A hit closer than this fraction of the segment to either end does not
	// count, so a point resting on a floor or a wall still sees out.
	endEps = 1e-4
)

// New builds a mesh from triangles in Hammer units.
func New(soup [][3][3]float32) *Mesh {
	type prim struct {
		min, max, c [3]float32
		i           int32
	}
	prims := make([]prim, 0, len(soup))
	for i, t := range soup {
		p := prim{min: t[0], max: t[0], i: int32(i)}
		for _, v := range t[1:] {
			for a := 0; a < 3; a++ {
				p.min[a] = min(p.min[a], v[a])
				p.max[a] = max(p.max[a], v[a])
			}
		}
		for a := 0; a < 3; a++ {
			p.c[a] = (p.min[a] + p.max[a]) / 2
		}
		if degenerate(t) {
			continue
		}
		prims = append(prims, p)
	}
	m := &Mesh{nodes: make([]node, 0, 2*len(prims)/leafSize+1)}

	var build func(ps []prim, depth int) int32
	build = func(ps []prim, depth int) int32 {
		idx := int32(len(m.nodes))
		m.nodes = append(m.nodes, node{})
		n := node{min: [3]float32{inf, inf, inf}, max: [3]float32{-inf, -inf, -inf}}
		cmin, cmax := n.min, n.max
		for _, p := range ps {
			for a := 0; a < 3; a++ {
				n.min[a] = min(n.min[a], p.min[a])
				n.max[a] = max(n.max[a], p.max[a])
				cmin[a] = min(cmin[a], p.c[a])
				cmax[a] = max(cmax[a], p.c[a])
			}
		}
		leaf := func() int32 {
			n.first, n.count = int32(len(m.tris)), int32(len(ps))
			for _, p := range ps {
				t := soup[p.i]
				m.tris = append(m.tris, tri{t[0], sub(t[1], t[0]), sub(t[2], t[0])})
			}
			m.nodes[idx] = n
			return idx
		}
		if len(ps) <= leafSize || depth >= maxDepth {
			return leaf()
		}
		// Binned SAH over all three axes.
		bestCost, bestAxis, bestSplit := float32(inf), -1, 0
		for a := 0; a < 3; a++ {
			ext := cmax[a] - cmin[a]
			if ext <= 0 {
				continue
			}
			var bmin, bmax [bins][3]float32
			var cnt [bins]int
			for b := range bmin {
				bmin[b] = [3]float32{inf, inf, inf}
				bmax[b] = [3]float32{-inf, -inf, -inf}
			}
			for _, p := range ps {
				b := min(int((p.c[a]-cmin[a])/ext*bins), bins-1)
				cnt[b]++
				for k := 0; k < 3; k++ {
					bmin[b][k] = min(bmin[b][k], p.min[k])
					bmax[b][k] = max(bmax[b][k], p.max[k])
				}
			}
			// Sweep from the right, then from the left.
			var rArea [bins]float32
			var rCnt [bins]int
			lo, hi, c := [3]float32{inf, inf, inf}, [3]float32{-inf, -inf, -inf}, 0
			for b := bins - 1; b > 0; b-- {
				c += cnt[b]
				for k := 0; k < 3; k++ {
					lo[k], hi[k] = min(lo[k], bmin[b][k]), max(hi[k], bmax[b][k])
				}
				rArea[b], rCnt[b] = area(lo, hi), c
			}
			lo, hi, c = [3]float32{inf, inf, inf}, [3]float32{-inf, -inf, -inf}, 0
			for b := 0; b < bins-1; b++ {
				c += cnt[b]
				for k := 0; k < 3; k++ {
					lo[k], hi[k] = min(lo[k], bmin[b][k]), max(hi[k], bmax[b][k])
				}
				if c == 0 || rCnt[b+1] == 0 {
					continue
				}
				cost := area(lo, hi)*float32(c) + rArea[b+1]*float32(rCnt[b+1])
				if cost < bestCost {
					bestCost, bestAxis, bestSplit = cost, a, b
				}
			}
		}
		if bestAxis < 0 || len(ps) <= 4*leafSize && bestCost >= area(n.min, n.max)*float32(len(ps)) {
			return leaf()
		}
		ext := cmax[bestAxis] - cmin[bestAxis]
		i, j := 0, len(ps)-1
		for i <= j {
			b := min(int((ps[i].c[bestAxis]-cmin[bestAxis])/ext*bins), bins-1)
			if b <= bestSplit {
				i++
			} else {
				ps[i], ps[j] = ps[j], ps[i]
				j--
			}
		}
		if i == 0 || i == len(ps) {
			return leaf()
		}
		build(ps[:i], depth+1)
		n.right = build(ps[i:], depth+1)
		m.nodes[idx] = n
		return idx
	}
	if len(prims) > 0 {
		build(prims, 0)
	}
	return m
}

const inf = float32(math.MaxFloat32)

func sub(a, b [3]float32) [3]float32 { return [3]float32{a[0] - b[0], a[1] - b[1], a[2] - b[2]} }

func area(lo, hi [3]float32) float32 {
	dx, dy, dz := hi[0]-lo[0], hi[1]-lo[1], hi[2]-lo[2]
	if dx < 0 {
		return 0
	}
	return dx*dy + dy*dz + dz*dx
}

func degenerate(t [3][3]float32) bool {
	e1, e2 := sub(t[1], t[0]), sub(t[2], t[0])
	return e1[1]*e2[2]-e1[2]*e2[1] == 0 && e1[2]*e2[0]-e1[0]*e2[2] == 0 && e1[0]*e2[1]-e1[1]*e2[0] == 0
}

// Triangles is the number of triangles under the BVH.
func (m *Mesh) Triangles() int { return len(m.tris) }

// Visible reports whether the segment from -> to crosses no triangle.
func (m *Mesh) Visible(from, to Vec) bool {
	if len(m.nodes) == 0 {
		return true
	}
	d := Vec{to[0] - from[0], to[1] - from[1], to[2] - from[2]}
	var inv Vec
	for a := 0; a < 3; a++ {
		inv[a] = 1 / d[a] // +-Inf on an axis-parallel segment is what the slab test wants
	}
	var stack [maxDepth + 2]int32
	sp := 0
	stack[sp] = 0
	sp++
	for sp > 0 {
		sp--
		n := &m.nodes[stack[sp]]
		if !slab(n, from, inv) {
			continue
		}
		if n.count > 0 {
			for k := n.first; k < n.first+n.count; k++ {
				if hit(&m.tris[k], from, d) {
					return false
				}
			}
			continue
		}
		self := stack[sp] // index of n, still in the slot just popped
		stack[sp] = self + 1
		stack[sp+1] = n.right
		sp += 2
	}
	return true
}

// slab tests the segment (t in [0,1]) against a node's box.
func slab(n *node, o, inv Vec) bool {
	t0, t1 := 0.0, 1.0
	for a := 0; a < 3; a++ {
		lo := (float64(n.min[a]) - o[a]) * inv[a]
		hi := (float64(n.max[a]) - o[a]) * inv[a]
		if lo > hi {
			lo, hi = hi, lo
		}
		// NaN (0 * Inf, a segment lying in a box face) compares false and is ignored.
		if lo > t0 {
			t0 = lo
		}
		if hi < t1 {
			t1 = hi
		}
		if t0 > t1 {
			return false
		}
	}
	return true
}

// hit is Moller-Trumbore, two-sided, restricted to the open segment.
func hit(t *tri, o, d Vec) bool {
	e1 := Vec{float64(t.e1[0]), float64(t.e1[1]), float64(t.e1[2])}
	e2 := Vec{float64(t.e2[0]), float64(t.e2[1]), float64(t.e2[2])}
	p := cross(d, e2)
	det := dot(e1, p)
	if det > -1e-12 && det < 1e-12 {
		return false
	}
	f := 1 / det
	s := Vec{o[0] - float64(t.v0[0]), o[1] - float64(t.v0[1]), o[2] - float64(t.v0[2])}
	u := f * dot(s, p)
	if u < 0 || u > 1 {
		return false
	}
	q := cross(s, e1)
	v := f * dot(d, q)
	if v < 0 || u+v > 1 {
		return false
	}
	tt := f * dot(e2, q)
	return tt > endEps && tt < 1-endEps
}

func dot(a, b Vec) float64 { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }

func cross(a, b Vec) Vec {
	return Vec{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}
