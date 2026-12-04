package demostats

import (
	"math"
	"testing"

	"github.com/golang/geo/r3"

	"github.com/Gamah/gamah-pug-plugin/web/internal/visibility"
)

// wallAt is a square wall across the X axis at x, or, far off, a mesh with nothing in the way.
func wallAt(x float32) *visibility.Mesh {
	a, b, c, d := [3]float32{x, -2000, -2000}, [3]float32{x, 2000, -2000}, [3]float32{x, 2000, 2000}, [3]float32{x, -2000, 2000}
	return visibility.New([][3][3]float32{{a, b, c}, {a, c, d}})
}

// duel: a (CT, at the origin) and b (T, 1000 units down +X) from tick 950 to 1100. The spotted flag
// rises at 1000 and a hurts b at 1032; tweak edits the timeline before it is analysed.
func duel(yaw float64, tweak func(*Timeline)) *Timeline {
	tl := &Timeline{TickRate: 64, Players: []Player{{0, 1, "a"}, {1, 2, "b"}},
		Rounds: []Round{{Start: 950, End: 3000}}}
	rifle := Weapon{Def: 7, Class: ClassRifle}
	for tick := 950; tick <= 1100; tick++ {
		spotted := uint64(0)
		if tick >= 1000 {
			spotted = 1
		}
		tl.Frames = append(tl.Frames, Frame{Tick: tick, Samples: []Sample{
			{Alive: true, Side: SideCT, Eye: r3.Vector{Z: 64}, Yaw: yaw, Weapon: rifle},
			{Alive: true, Side: SideT, Eye: r3.Vector{X: 1000, Z: 64}, Origin: r3.Vector{X: 1000}, SpottedBy: spotted},
		}})
	}
	tl.Hurts = []Hurt{{Tick: 1032, Attacker: 0, Victim: 1, Damage: 27, Weapon: rifle}}
	if tweak != nil {
		tweak(tl)
	}
	return tl
}

func ttdOf(t *testing.T, tl *Timeline, mesh *visibility.Mesh) (float64, *PlayerStats) {
	t.Helper()
	for _, p := range Analyze(tl, nil, mesh).Players {
		if p.SteamID == 1 {
			if p.TTDN == 0 {
				return -1, p
			}
			return p.TTDMsSum / float64(p.TTDN), p
		}
	}
	t.Fatal("no stats for a")
	return 0, nil
}

func TestSightStartsAtMeshLineOfSight(t *testing.T) {
	fromMesh := float64(1032-950) * 1000 / 64
	fromFlag := float64(1032-1000) * 1000 / 64
	cases := []struct {
		name  string
		yaw   float64
		mesh  *visibility.Mesh
		tweak func(*Timeline)
		want  float64
	}{
		{"no mesh: the spotted flag", 0, nil, nil, fromFlag},
		{"clear line: the mesh, before the flag", 0, wallAt(5000), nil, fromMesh},
		{"wall in the way: the flag", 0, wallAt(500), nil, fromFlag},
		{"facing away: the flag", 180, wallAt(5000), nil, fromFlag},
		{"smoke on the line: the flag", 0, wallAt(5000), func(tl *Timeline) {
			tl.Smokes = []Smoke{{Start: 800, End: 5000, Pos: r3.Vector{X: 500}}}
		}, fromFlag},
		{"smoke gone: the mesh", 0, wallAt(5000), func(tl *Timeline) {
			tl.Smokes = []Smoke{{Start: 100, End: 949, Pos: r3.Vector{X: 500}}}
		}, fromMesh},
		{"flashed: the flag", 0, wallAt(5000), func(tl *Timeline) {
			tl.Flashes = []Flash{{Tick: 890, Attacker: 1, Victim: 0, Seconds: 3}} // to tick 1082
		}, fromFlag},
	}
	for _, c := range cases {
		got, _ := ttdOf(t, duel(c.yaw, c.tweak), c.mesh)
		if math.Abs(got-c.want) > 0.01 {
			t.Errorf("%s: ttd %.1f, want %.1f", c.name, got, c.want)
		}
	}
}

func TestFightUnderwayIsNoReaction(t *testing.T) {
	rifle := Weapon{Def: 7, Class: ClassRifle}
	for _, c := range []struct {
		name  string
		shot  r3.Vector
		hurt  bool
		react bool
	}{
		{"prefire at them", r3.Vector{X: 1}, false, false},
		{"shot elsewhere", r3.Vector{Y: 1}, false, true},
		{"already hurt them", r3.Vector{Y: 1}, true, false},
	} {
		tl := duel(0, func(tl *Timeline) {
			tl.Shots = []Shot{{Tick: 995, Player: 0, Weapon: rifle, Dir: c.shot}}
			if c.hurt {
				tl.Hurts = append([]Hurt{{Tick: 980, Attacker: 0, Victim: 1, Damage: 10, Weapon: rifle}}, tl.Hurts...)
			}
		})
		got, p := ttdOf(t, tl, nil)
		if p.Engagements != 1 {
			t.Errorf("%s: %d engagements", c.name, p.Engagements)
		}
		if (got >= 0) != c.react || (p.SnapN > 0) != c.react || (p.CrosshairN > 0) != c.react {
			t.Errorf("%s: ttd %.1f snap %d placement %d, want reaction %v", c.name, got, p.SnapN, p.CrosshairN, c.react)
		}
		if p.TrackTicks == 0 {
			t.Errorf("%s: tracking dropped", c.name)
		}
	}
}

func TestTTDOverTwoSecondsIsNotAReaction(t *testing.T) {
	tl := duel(0, func(tl *Timeline) {
		for i := range tl.Frames {
			tl.Frames[i].Samples[1].SpottedBy = 1 // seen from tick 950
		}
		tl.Hurts[0].Tick = 950 + tl.Ticks(2100)
		for tick := 1101; tick <= tl.Hurts[0].Tick; tick++ {
			f := tl.Frames[len(tl.Frames)-1]
			f.Tick = tick
			tl.Frames = append(tl.Frames, Frame{Tick: tick, Samples: append([]Sample(nil), f.Samples...)})
		}
	})
	if got, p := ttdOf(t, tl, nil); got >= 0 || p.Engagements != 1 {
		t.Fatalf("ttd %.1f, engagements %d", got, p.Engagements)
	}
}
