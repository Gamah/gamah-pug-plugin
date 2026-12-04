package demostats

import (
	"math"
	"sort"

	"github.com/golang/geo/r3"

	"github.com/Gamah/gamah-pug-plugin/web/internal/visibility"
)

// When a player could see an enemy. The engine's spotted flag is late for this: it rises a median
// 250-350 ms after a clear line on the map mesh and only once the spotter already faces the enemy
// [SOURCE: gpp-viscompare over 20 pug demos on 14 maps, CS2 1.42.0.1, 2026-12-04]. So with a mesh,
// an enemy is seen when any body point has a clear line from the spotter's eyes, inside the
// spotter's field of view, while the spotter is not flashed; the spotted flag counts too, because
// the mesh keeps grates and railings that the game lets you see through. A sightline through a
// smoke falls back to the spotted flag alone: the mesh has no smokes in it.
const (
	// Horizontal half-angle. 4:3 at the game's fixed fov 90 sees 45 either side, 16:9 about 53;
	// the narrower one never starts a sighting on an enemy who was off someone's screen.
	fovHalfDeg = 45.0
	// A cloud is modelled as a sphere this wide around a point lifted off the ground it bloomed on.
	// It is generous on purpose: a sightline it wrongly calls smoked only falls back to the spotted
	// flag, while one it misses would count an enemy hidden in smoke as seen.
	smokeRadius = 200.0
	smokeLift   = 48.0
)

// sight answers seen(a, v) for one frame at a time.
type sight struct {
	mesh    *visibility.Mesh // nil: the spotted flag alone
	t       *Timeline
	blind   [][][2]int // per player: [from, to] ticks flashed
	smokes  []Smoke    // sorted by Start
	upNow   []r3.Vector
	upTick  int
	maxSpan int // longest cloud, ticks; bounds the backward scan
}

func newSight(t *Timeline, mesh *visibility.Mesh) *sight {
	s := &sight{mesh: mesh, t: t, blind: make([][][2]int, len(t.Players)), upTick: -1}
	for _, f := range t.Flashes {
		if f.Victim >= 0 && f.Victim < len(s.blind) {
			s.blind[f.Victim] = append(s.blind[f.Victim], [2]int{f.Tick, f.Tick + t.Ticks(f.Seconds*1000)})
		}
	}
	last := 0
	if len(t.Frames) > 0 {
		last = t.Frames[len(t.Frames)-1].Tick
	}
	s.smokes = append([]Smoke(nil), t.Smokes...)
	sort.Slice(s.smokes, func(i, j int) bool { return s.smokes[i].Start < s.smokes[j].Start })
	for i := range s.smokes {
		if s.smokes[i].End == 0 { // still up when the demo ended
			s.smokes[i].End = max(last, s.smokes[i].Start)
		}
		s.maxSpan = max(s.maxSpan, s.smokes[i].End-s.smokes[i].Start)
	}
	return s
}

func (s *sight) flashed(p, tick int) bool {
	for _, b := range s.blind[p] {
		if tick >= b[0] && tick <= b[1] {
			return true
		}
	}
	return false
}

// clouds are the smoke centres up at tick.
func (s *sight) clouds(tick int) []r3.Vector {
	if tick == s.upTick {
		return s.upNow
	}
	s.upTick, s.upNow = tick, s.upNow[:0]
	i := sort.Search(len(s.smokes), func(i int) bool { return s.smokes[i].Start > tick })
	for j := i - 1; j >= 0 && tick-s.smokes[j].Start <= s.maxSpan; j-- {
		if tick <= s.smokes[j].End {
			s.upNow = append(s.upNow, s.smokes[j].Pos.Add(r3.Vector{Z: smokeLift}))
		}
	}
	return s.upNow
}

// seen reports whether a could see v at tick.
func (s *sight) seen(tick, a, v int, sa, sv *Sample) bool {
	spotted := sv.SpottedBy&(1<<uint(a)) != 0
	if s.mesh == nil || spotted {
		return spotted
	}
	if s.flashed(a, tick) || !inFov(sa, sv.Eye) {
		return false
	}
	if smokedLine(sa.Eye, chest(sv), s.clouds(tick)) {
		return false
	}
	for _, p := range bodyPoints(sa, sv) {
		if s.mesh.Visible(vec(sa.Eye), vec(p)) {
			return true
		}
	}
	return false
}

func vec(v r3.Vector) visibility.Vec { return visibility.Vec{v.X, v.Y, v.Z} }

// inFov: is target within the horizontal field of view of a player looking along yaw?
func inFov(sa *Sample, target r3.Vector) bool {
	d := target.Sub(sa.Eye)
	if d.X == 0 && d.Y == 0 {
		return true
	}
	return math.Abs(math.Remainder(math.Atan2(d.Y, d.X)*180/math.Pi-sa.Yaw, 360)) <= fovHalfDeg
}

func height(sv *Sample) float64 {
	if h := sv.Eye.Z - sv.Origin.Z; h > 0 {
		return h
	}
	return 64
}

func chest(sv *Sample) r3.Vector {
	return sv.Eye.Sub(r3.Vector{Z: height(sv) * 0.25})
}

// bodyPoints are the points of v that count as seeing them, most often visible first: chest, head,
// pelvis, both shoulders, the top of the head, the feet.
func bodyPoints(sa, sv *Sample) [7]r3.Vector {
	h := height(sv)
	org := sv.Eye.Sub(r3.Vector{Z: h})
	d := sv.Eye.Sub(sa.Eye)
	side := r3.Vector{X: -d.Y, Y: d.X}
	if n := side.Norm(); n > 0 {
		side = side.Mul(14 / n)
	}
	sh := org.Add(r3.Vector{Z: h * 0.85})
	return [7]r3.Vector{
		chest(sv), sv.Eye, org.Add(r3.Vector{Z: h * 0.5}),
		sh.Add(side), sh.Sub(side), sv.Eye.Add(r3.Vector{Z: 8}), org.Add(r3.Vector{Z: 6}),
	}
}

// smokedLine: does the segment a-b pass through any cloud?
func smokedLine(a, b r3.Vector, clouds []r3.Vector) bool {
	ab := b.Sub(a)
	l2 := ab.Norm2()
	for _, c := range clouds {
		t := 0.0
		if l2 > 0 {
			t = math.Max(0, math.Min(1, c.Sub(a).Dot(ab)/l2))
		}
		if a.Add(ab.Mul(t)).Sub(c).Norm() < smokeRadius {
			return true
		}
	}
	return false
}

// Sighter exposes the parts of the sight rule, for gpp-viscompare to check against demos.
type Sighter struct{ s *sight }

func NewSighter(t *Timeline, mesh *visibility.Mesh) Sighter { return Sighter{newSight(t, mesh)} }

// Seen is the rule the stats use.
func (x Sighter) Seen(tick, a, v int, sa, sv *Sample) bool { return x.s.seen(tick, a, v, sa, sv) }

// Parts: any body point clear of the mesh, inside the field of view, a flashed, the line to the
// chest through a cloud. Seen is spotted || (los && fov && !flashed && !smoked).
func (x Sighter) Parts(tick, a int, sa, sv *Sample) (los, fov, flashed, smoked bool) {
	for _, p := range bodyPoints(sa, sv) {
		if x.s.mesh.Visible(vec(sa.Eye), vec(p)) {
			los = true
			break
		}
	}
	return los, inFov(sa, sv.Eye), x.s.flashed(a, tick), smokedLine(sa.Eye, chest(sv), x.s.clouds(tick))
}
