package visibility

import (
	"math/rand"
	"path/filepath"
	"testing"
)

// quad is two triangles spanning the rectangle a-b-c-d.
func quad(a, b, c, d [3]float32) [][3][3]float32 {
	return [][3][3]float32{{a, b, c}, {a, c, d}}
}

// A wall in the plane x=0, y in [-100,100], z in [0,100].
func wall() [][3][3]float32 {
	return quad([3]float32{0, -100, 0}, [3]float32{0, 100, 0}, [3]float32{0, 100, 100}, [3]float32{0, -100, 100})
}

func TestWall(t *testing.T) {
	m := New(wall())
	cases := []struct {
		name     string
		from, to Vec
		want     bool
	}{
		{"through", Vec{-50, 0, 50}, Vec{50, 0, 50}, false},
		{"over", Vec{-50, 0, 150}, Vec{50, 0, 150}, true},
		{"beside", Vec{-50, 150, 50}, Vec{50, 150, 50}, true},
		{"same side", Vec{-50, 0, 50}, Vec{-10, 50, 20}, true},
		{"parallel to wall", Vec{-1, -200, 50}, Vec{-1, 200, 50}, true},
		{"axis-parallel through", Vec{-50, 10, 10}, Vec{50, 10, 10}, false},
		{"ends on the wall", Vec{-50, 0, 50}, Vec{0, 0, 50}, true},
		{"starts on the wall", Vec{0, 0, 50}, Vec{50, 0, 50}, true},
		{"diagonal through", Vec{-50, -50, 10}, Vec{50, 50, 90}, false},
		{"zero length", Vec{5, 5, 5}, Vec{5, 5, 5}, true},
	}
	for _, c := range cases {
		if got := m.Visible(c.from, c.to); got != c.want {
			t.Errorf("%s: Visible = %v, want %v", c.name, got, c.want)
		}
		if got := m.Visible(c.to, c.from); got != c.want {
			t.Errorf("%s reversed: Visible = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestEmpty(t *testing.T) {
	if !New(nil).Visible(Vec{0, 0, 0}, Vec{1, 1, 1}) {
		t.Fatal("an empty mesh blocks nothing")
	}
}

// A room of random boxes: the BVH must agree with testing every triangle.
func TestAgainstBruteForce(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	var soup [][3][3]float32
	for i := 0; i < 300; i++ {
		x, y, z := r.Float32()*2000-1000, r.Float32()*2000-1000, r.Float32()*400
		w, d, h := 10+r.Float32()*100, 10+r.Float32()*100, 10+r.Float32()*100
		soup = append(soup, box([3]float32{x, y, z}, [3]float32{x + w, y + d, z + h})...)
	}
	m := New(soup)
	all := make([]tri, len(soup))
	for i, s := range soup {
		all[i] = tri{s[0], sub(s[1], s[0]), sub(s[2], s[0])}
	}
	blocked := 0
	for i := 0; i < 20000; i++ {
		a := Vec{r.Float64()*2400 - 1200, r.Float64()*2400 - 1200, r.Float64() * 500}
		b := Vec{r.Float64()*2400 - 1200, r.Float64()*2400 - 1200, r.Float64() * 500}
		want := true
		d := Vec{b[0] - a[0], b[1] - a[1], b[2] - a[2]}
		for k := range all {
			if hit(&all[k], a, d) {
				want = false
				break
			}
		}
		if !want {
			blocked++
		}
		if got := m.Visible(a, b); got != want {
			t.Fatalf("ray %d %v -> %v: BVH %v, brute force %v", i, a, b, got, want)
		}
	}
	if blocked < 1000 || blocked > 19000 {
		t.Fatalf("degenerate test scene: %d of 20000 blocked", blocked)
	}
}

func box(lo, hi [3]float32) [][3][3]float32 {
	p := func(x, y, z int) [3]float32 {
		return [3]float32{[]float32{lo[0], hi[0]}[x], []float32{lo[1], hi[1]}[y], []float32{lo[2], hi[2]}[z]}
	}
	var out [][3][3]float32
	out = append(out, quad(p(0, 0, 0), p(1, 0, 0), p(1, 1, 0), p(0, 1, 0))...)
	out = append(out, quad(p(0, 0, 1), p(1, 0, 1), p(1, 1, 1), p(0, 1, 1))...)
	out = append(out, quad(p(0, 0, 0), p(1, 0, 0), p(1, 0, 1), p(0, 0, 1))...)
	out = append(out, quad(p(0, 1, 0), p(1, 1, 0), p(1, 1, 1), p(0, 1, 1))...)
	out = append(out, quad(p(0, 0, 0), p(0, 1, 0), p(0, 1, 1), p(0, 0, 1))...)
	out = append(out, quad(p(1, 0, 0), p(1, 1, 0), p(1, 1, 1), p(1, 0, 1))...)
	return out
}

func TestWriteLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wall.mesh")
	if err := Write(path, append(wall(), box([3]float32{100, 0, 0}, [3]float32{110, 10, 10})...)); err != nil {
		t.Fatal(err)
	}
	m, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if m.Triangles() != 14 {
		t.Fatalf("Triangles = %d, want 14", m.Triangles())
	}
	if m.Visible(Vec{-50, 0, 50}, Vec{50, 0, 50}) {
		t.Fatal("the wall did not survive the round trip")
	}
}

func BenchmarkVisible(b *testing.B) {
	r := rand.New(rand.NewSource(2))
	var soup [][3][3]float32
	for i := 0; i < 20000; i++ {
		x, y, z := r.Float32()*8000-4000, r.Float32()*8000-4000, r.Float32()*800
		soup = append(soup, box([3]float32{x, y, z}, [3]float32{x + 50, y + 50, z + 50})...)
	}
	m := New(soup)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a := Vec{r.Float64()*8000 - 4000, r.Float64()*8000 - 4000, r.Float64() * 800}
		c := Vec{a[0] + r.Float64()*2000 - 1000, a[1] + r.Float64()*2000 - 1000, a[2]}
		m.Visible(a, c)
	}
}
