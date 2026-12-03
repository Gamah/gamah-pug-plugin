// gpp-viscompare measures mesh line of sight against the engine's networked
// spotted flag over the live rounds of a demo.
//
//	gpp-viscompare -demo match.dem -mesh de_dust2.mesh [-stride 2]
//
// For every sampled tick of a live round (freeze time over, round not yet
// won, not paused) and every alive player A and alive enemy B it computes:
//
//	los    any of B's head, chest or pelvis visible from A's eyes on the mesh
//	fov    los, and B within A's horizontal field of view (-fov, default 90)
//	smoke  fov, and that sightline not through an active smoke (-smoke-radius)
//	flash  smoke, and A not flashed
//	spot   bit A set in B's m_entitySpottedState.m_bSpottedByMask
package main

import (
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"sort"
	"time"

	"github.com/golang/geo/r3"
	dem "github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/common"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/events"

	"github.com/Gamah/gamah-pug-plugin/web/internal/visibility"
)

var (
	demoPath    = flag.String("demo", "", "demo file")
	meshPath    = flag.String("mesh", "", "mesh from gpp-mesh")
	stride      = flag.Int("stride", 2, "sample every Nth tick")
	fovDeg      = flag.Float64("fov", 90, "horizontal field of view, degrees")
	smokeRadius = flag.Float64("smoke-radius", 144, "smoke modelled as a sphere of this radius (a heuristic, not the engine's voxel volume)")
	gapMs       = flag.Float64("gap", 1000, "both signals false this long ends a sighting episode, ms")
	notable     = flag.Int("notable", 8, "longest disagreement runs to list per kind")
)

// Target points as fractions of the pawn's eye height above its origin.
var bodyPoints = []float64{1.0, 0.75, 0.5} // head, chest, pelvis

type pairKey struct{ a, b int } // controller entity indices: spotter, spotted

// The mesh signals, each compared with the spotted flag.
var signalNames = []string{"los", "los+fov", "los+fov-smoke", "los+fov-smoke-flash", "chest+fov-smoke", "all3+fov-smoke"}

const headline = 3 // the signal the disagreement runs are listed against

var angleEdges = [9]float64{15, 30, 40, 45, 50, 55, 60, 75, 90}

type run struct {
	kind           string // "mesh-only" or "spotted-only"
	start, end     int
	a, b           string
	dist           float64
	inFov          bool
	smoked         bool
	blind          bool
	recentLos      bool // spotted-only: los was true within the last 500 ms
	widerBodyLos   bool // spotted-only: feet or shoulders visible though head/chest/pelvis are not
	startA, startB r3.Vector
}

// state is everything accumulated since the last match start; a new match
// start throws it away, so only the final match's rounds count.
type state struct {
	samples   int
	ticks     int
	rounds    int
	mat       []matrix
	tim       []timing
	ep        []map[pairKey]*episode
	angles    [10][2]int // los samples by |angle off yaw|: [not spotted, spotted]
	lastLos   map[pairKey]int
	runs      map[pairKey]*run
	done      []run
	bits      map[string][3]int // mapping -> enemy, teammate, nobody
	fnReasons map[string]int
	fpReasons map[string]int
	rays      int
	kills     killCheck
}

func newState() *state {
	ep := make([]map[pairKey]*episode, len(signalNames))
	for i := range ep {
		ep[i] = map[pairKey]*episode{}
	}
	return &state{ep: ep,
		mat: make([]matrix, len(signalNames)), tim: make([]timing, len(signalNames)),
		lastLos: map[pairKey]int{}, runs: map[pairKey]*run{},
		bits: map[string][3]int{}, fnReasons: map[string]int{}, fpReasons: map[string]int{},
	}
}

func main() {
	flag.Parse()
	if *demoPath == "" || *meshPath == "" {
		flag.Usage()
		os.Exit(2)
	}
	t0 := time.Now()
	mesh, err := visibility.Load(*meshPath)
	if err != nil {
		log.Fatal(err)
	}
	loadDur := time.Since(t0)

	f, err := os.Open(*demoPath)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	p := dem.NewParser(f)
	defer p.Close()
	gs := p.GameState()

	st := newState()
	resets := 0
	inRound := false
	smokes := map[int]r3.Vector{}
	var tickMs float64
	var losDur time.Duration

	reset := func() {
		if gs.IsWarmupPeriod() {
			return
		}
		st = newState()
		if inRound { // the announcement can land on the freeze-end tick
			st.rounds = 1
		}
		resets++
	}
	p.RegisterEventHandler(func(events.MatchStart) { reset() })
	p.RegisterEventHandler(func(events.AnnouncementMatchStarted) { reset() })
	p.RegisterEventHandler(func(events.RoundFreezetimeEnd) {
		inRound = true
		st.rounds++
	})
	endRound := func() {
		if !inRound {
			return
		}
		inRound = false
		for i, m := range st.ep {
			for _, e := range m {
				e.close(tickMs, &st.tim[i])
			}
		}
		for k := range st.runs {
			st.closeRun(k)
		}
		clear(st.lastLos)
		clear(smokes)
	}
	p.RegisterEventHandler(func(events.RoundEnd) { endRound() })
	p.RegisterEventHandler(func(events.RoundStart) { endRound() })
	p.RegisterEventHandler(func(e events.Kill) {
		if inRound && !gs.IsWarmupPeriod() && tickMs > 0 {
			st.kill(e, gs.IngameTick(), mesh, smokes, tickMs)
		}
	})
	p.RegisterEventHandler(func(e events.SmokeStart) { smokes[e.GrenadeEntityID] = e.Position })
	p.RegisterEventHandler(func(e events.SmokeExpired) { delete(smokes, e.GrenadeEntityID) })

	lastTick := -1
	for {
		more, err := p.ParseNextFrame()
		if err != nil {
			log.Fatal(err)
		}
		if !more {
			break
		}
		tick := gs.IngameTick()
		if tick == lastTick || tick%*stride != 0 || !inRound || gs.IsWarmupPeriod() || paused(gs) {
			continue
		}
		lastTick = tick
		if tickMs == 0 {
			tickMs = 1000 / p.TickRate()
		}
		t := time.Now()
		st.sampleTick(tick, gs, mesh, smokes, tickMs)
		losDur += time.Since(t)
	}
	endRound()
	total := time.Since(t0)
	st.report(resets, tickMs, mesh.Triangles(), loadDur, losDur, total)
}

func paused(gs dem.GameState) bool {
	r := gs.Rules()
	if r == nil || r.Entity() == nil {
		return false
	}
	for _, name := range []string{"m_pGameRules.m_bGamePaused", "m_pGameRules.m_bMatchWaitingForResume",
		"m_pGameRules.m_bTechnicalTimeOut", "m_pGameRules.m_bTerroristTimeOutActive", "m_pGameRules.m_bCTTimeOutActive"} {
		if v, ok := r.Entity().PropertyValue(name); ok && v.Any != nil && v.BoolVal() {
			return true
		}
	}
	return false
}

func vec(v r3.Vector) visibility.Vec { return visibility.Vec{v.X, v.Y, v.Z} }

type pl struct {
	p     *common.Player
	eye   r3.Vector
	org   r3.Vector
	h     float64
	yaw   float64
	mask  uint64
	blind bool
}

func snapshot(p *common.Player) (pl, bool) {
	pawn := p.PlayerPawnEntity()
	if pawn == nil {
		return pl{}, false
	}
	eye, ok := p.PositionEyes()
	if !ok {
		return pl{}, false
	}
	org := p.Position()
	var mask uint64
	if v, ok := pawn.PropertyValue("m_bSpottedByMask.0000"); ok && v.Any != nil {
		mask = v.UInt64() & 0xFFFFFFFF
	}
	if v, ok := pawn.PropertyValue("m_bSpottedByMask.0001"); ok && v.Any != nil {
		mask |= (v.UInt64() & 0xFFFFFFFF) << 32
	}
	return pl{p: p, eye: eye, org: org, h: eye.Z - org.Z, yaw: float64(p.ViewDirectionX()),
		mask: mask, blind: p.FlashDurationTimeRemaining() > 0}, true
}

// killCheck is ground truth: a gun kill that penetrated nothing had a clear
// line from the killer's eyes to the victim. What did each signal say?
type killCheck struct {
	n, meshLos, meshWider, spot, inFov, smokeEvt, smokeHeur, smokeBoth int
	spotRecent, meshRecent                                             int       // true within 250 ms before the kill
	leadMesh, leadSpot                                                 []float64 // ms from first sighting to the kill
	missed                                                             []string
}

func (s *state) kill(e events.Kill, tick int, mesh *visibility.Mesh, smokes map[int]r3.Vector, tickMs float64) {
	if e.Killer == nil || e.Victim == nil || e.Weapon == nil || e.Killer.Team == e.Victim.Team || e.PenetratedObjects > 0 {
		return
	}
	if c := e.Weapon.Class(); c < common.EqClassPistols || c > common.EqClassRifle {
		return
	}
	a, ok1 := snapshot(e.Killer)
	b, ok2 := snapshot(e.Victim)
	if !ok1 || !ok2 {
		return
	}
	k := &s.kills
	k.n++
	los := false
	var seen r3.Vector
	for _, f := range bodyPoints {
		pt := b.org.Add(r3.Vector{Z: b.h * f})
		if mesh.Visible(vec(a.eye), vec(pt)) {
			los, seen = true, pt
			break
		}
	}
	wider := los || widerLos(mesh, &a, &b)
	spot := b.mask&(1<<uint(a.p.EntityID-1)) != 0
	d := b.org.Add(r3.Vector{Z: b.h * 0.75}).Sub(a.eye)
	if math.Abs(math.Remainder(math.Atan2(d.Y, d.X)*180/math.Pi-a.yaw, 360)) <= *fovDeg/2 {
		k.inFov++
	}
	heur := throughSmoke(a.eye, seen, smokes) && los
	if e.ThroughSmoke {
		k.smokeEvt++
	}
	if heur {
		k.smokeHeur++
	}
	if heur && e.ThroughSmoke {
		k.smokeBoth++
	}
	if los {
		k.meshLos++
	}
	if wider {
		k.meshWider++
	} else if len(k.missed) < *notable {
		k.missed = append(k.missed, fmt.Sprintf("tick %d %s -> %s %s eye=(%.0f,%.0f,%.0f) victim=(%.0f,%.0f,%.0f)",
			tick, a.p.Name, b.p.Name, e.Weapon, a.eye.X, a.eye.Y, a.eye.Z, b.org.X, b.org.Y, b.org.Z))
	}
	if spot {
		k.spot++
	}
	if ep := s.ep[headline][pairKey{a.p.EntityID, b.p.EntityID}]; ep != nil && ep.open {
		if ep.firstSig >= 0 {
			k.leadMesh = append(k.leadMesh, float64(tick-ep.firstSig)*tickMs)
		}
		if ep.firstSpot >= 0 {
			k.leadSpot = append(k.leadSpot, float64(tick-ep.firstSpot)*tickMs)
			if float64(tick-ep.lastSpot)*tickMs <= 250 {
				k.spotRecent++
			}
		}
		if ep.firstSig >= 0 && float64(tick-ep.lastSig)*tickMs <= 250 {
			k.meshRecent++
		}
	}
}

func (s *state) sampleTick(tick int, gs dem.GameState, mesh *visibility.Mesh, smokes map[int]r3.Vector, tickMs float64) {
	var ps []pl
	byEnt := map[int]*common.Player{}
	byUser := map[int]*common.Player{}
	for _, p := range gs.Participants().Playing() {
		byEnt[p.EntityID] = p
		byUser[p.UserID] = p
		if !p.IsAlive() {
			continue
		}
		if x, ok := snapshot(p); ok {
			ps = append(ps, x)
		}
	}
	s.ticks++

	// Which numbering do the mask bits use? Tally each candidate.
	for _, b := range ps {
		for bit := 0; bit < 64; bit++ {
			if b.mask&(1<<bit) == 0 {
				continue
			}
			for name, who := range map[string]*common.Player{
				"controller index - 1": byEnt[bit+1], "controller index": byEnt[bit], "user id": byUser[bit]} {
				c := s.bits[name]
				switch {
				case who == nil || !who.IsAlive():
					c[2]++
				case who.Team != b.p.Team:
					c[0]++
				default:
					c[1]++
				}
				s.bits[name] = c
			}
		}
	}

	half := *fovDeg / 2
	for i := range ps {
		a := &ps[i]
		for j := range ps {
			b := &ps[j]
			if a.p.Team == b.p.Team {
				continue
			}
			k := pairKey{a.p.EntityID, b.p.EntityID}
			var vis [3]bool
			nvis := 0
			var seen r3.Vector
			for n, f := range bodyPoints {
				pt := b.org.Add(r3.Vector{Z: b.h * f})
				s.rays++
				if mesh.Visible(vec(a.eye), vec(pt)) {
					vis[n] = true
					if nvis == 0 {
						seen = pt
					}
					nvis++
				}
			}
			los := nvis > 0
			chest := b.org.Add(r3.Vector{Z: b.h * 0.75})
			d := chest.Sub(a.eye)
			ang := math.Abs(math.Remainder(math.Atan2(d.Y, d.X)*180/math.Pi-a.yaw, 360))
			inFov := ang <= half
			smoked := false
			if los {
				smoked = throughSmoke(a.eye, seen, smokes)
			}
			spot := b.mask&(1<<uint(a.p.EntityID-1)) != 0
			if los && !smoked {
				bi := sort.SearchFloat64s(angleEdges[:], ang)
				if spot {
					s.angles[bi][1]++
				} else {
					s.angles[bi][0]++
				}
			}
			clear3 := inFov && !smoked
			sigs := []bool{los, los && inFov, los && clear3, los && clear3 && !a.blind,
				vis[1] && clear3 && !throughSmoke(a.eye, chest, smokes),
				nvis == 3 && clear3}

			s.samples++
			gap := int(math.Round(*gapMs / tickMs))
			for i, sig := range sigs {
				s.mat[i].add(sig, spot)
				e := s.ep[i][k]
				if e == nil {
					e = &episode{}
					s.ep[i][k] = e
				}
				e.step(tick, sig, spot, gap, tickMs, &s.tim[i])
			}

			// Diagnose the disagreements, against plain mesh LOS.
			recent := false
			if t, ok := s.lastLos[k]; ok && float64(tick-t)*tickMs <= 500 {
				recent = true
			}
			if los {
				s.lastLos[k] = tick
			}
			wider := false
			switch {
			case los && !spot:
				s.fnReasons["total"]++
				if !inFov {
					s.fnReasons["out of fov"]++
				}
				if smoked {
					s.fnReasons["through smoke"]++
				}
				if a.blind {
					s.fnReasons["spotter blind"]++
				}
				if inFov && !smoked && !a.blind {
					s.fnReasons["none of those"]++
				}
			case spot && !los:
				s.rays += 4
				wider = widerLos(mesh, a, b)
				s.fpReasons["total"]++
				if recent {
					s.fpReasons["los within 500 ms"]++
				}
				if wider {
					s.fpReasons["feet or shoulders visible"]++
				}
				if !recent && !wider {
					s.fpReasons["neither"]++
				}
			}

			// Runs are against the full signal, so smoke and FOV are explained away.
			kind := ""
			if sigs[headline] && !spot {
				kind = "mesh-only"
			} else if spot && !sigs[headline] {
				kind = "spotted-only"
			}
			r := s.runs[k]
			if r != nil && r.kind != kind {
				s.closeRun(k)
				r = nil
			}
			if r == nil && kind != "" {
				r = &run{kind: kind, start: tick, a: a.p.Name, b: b.p.Name, dist: d.Norm(), inFov: inFov,
					smoked: smoked, blind: a.blind, recentLos: recent, widerBodyLos: wider, startA: a.eye, startB: b.org}
				s.runs[k] = r
			}
			if r != nil {
				r.end = tick
			}
		}
	}
}

func (s *state) closeRun(k pairKey) {
	if r := s.runs[k]; r != nil {
		s.done = append(s.done, *r)
		delete(s.runs, k)
	}
}

// widerLos tries the feet and the shoulders, for spotted-only samples.
func widerLos(mesh *visibility.Mesh, a, b *pl) bool {
	d := b.org.Sub(a.org)
	side := r3.Vector{X: -d.Y, Y: d.X}.Normalize().Mul(14)
	sh := b.org.Add(r3.Vector{Z: b.h * 0.85})
	for _, pt := range []r3.Vector{b.org.Add(r3.Vector{Z: 6}), sh.Add(side), sh.Sub(side), b.org.Add(r3.Vector{Z: b.h + 8})} {
		if mesh.Visible(vec(a.eye), vec(pt)) {
			return true
		}
	}
	return false
}

// throughSmoke: does the segment pass within smokeRadius of a smoke centre?
// The centre is lifted off the detonation point, which is on the ground.
func throughSmoke(a, b r3.Vector, smokes map[int]r3.Vector) bool {
	ab := b.Sub(a)
	l2 := ab.Norm2()
	for _, c := range smokes {
		c = c.Add(r3.Vector{Z: 48})
		t := 0.0
		if l2 > 0 {
			t = math.Max(0, math.Min(1, c.Sub(a).Dot(ab)/l2))
		}
		if a.Add(ab.Mul(t)).Sub(c).Norm() < *smokeRadius {
			return true
		}
	}
	return false
}

func (s *state) report(resets int, tickMs float64, tris int, load, los, total time.Duration) {
	w := os.Stdout
	fmt.Fprintf(w, "match starts seen (outside warmup): %d; counted from the last one\n", resets)
	fmt.Fprintf(w, "live rounds %d, sampled ticks %d (stride %d, %.1f ms/tick), pair samples %d, rays %d\n",
		s.rounds, s.ticks, *stride, tickMs, s.samples, s.rays)
	fmt.Fprintf(w, "mesh %d tris, load+BVH %v; LOS work %v (%.2f us/ray); total %v\n",
		tris, load.Round(time.Millisecond), los.Round(time.Millisecond),
		float64(los.Microseconds())/float64(max(s.rays, 1)), total.Round(time.Millisecond))

	fmt.Fprintln(w, "\nspotted-mask bit mapping (set bits that name an alive enemy / teammate / nobody):")
	names := make([]string, 0, len(s.bits))
	for k := range s.bits {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		c := s.bits[k]
		fmt.Fprintf(w, "  %-22s %d / %d / %d\n", k, c[0], c[1], c[2])
	}

	fmt.Fprintf(w, "\nagreement per (spotter, enemy, tick) sample; sig = the mesh signal:\n")
	for i, n := range signalNames {
		s.mat[i].print(w, n)
	}

	fmt.Fprintf(w, "\nsighting episodes (gap %.0f ms), spotted minus mesh in ms; on = first tick, off = last tick:\n", *gapMs)
	for i, n := range signalNames {
		s.tim[i].print(w, n)
	}

	fmt.Fprintln(w, "\nP(spotted) for clear (los, no smoke) samples by enemy's angle off the spotter's yaw:")
	lo := 0.0
	for i, c := range s.angles {
		hi := "180"
		if i < len(angleEdges) {
			hi = fmt.Sprint(angleEdges[i])
		}
		fmt.Fprintf(w, "  %3.0f..%-4s %7d samples  P(spotted) %.3f\n", lo, hi, c[0]+c[1], float64(c[1])/float64(max(c[0]+c[1], 1)))
		if i < len(angleEdges) {
			lo = angleEdges[i]
		}
	}

	fmt.Fprintf(w, "\nlos-only samples (mesh sees, flag not), reasons (not exclusive): %v\n", s.fnReasons)
	fmt.Fprintf(w, "spotted-only samples (flag set, mesh blocked), reasons: %v\n", s.fpReasons)

	k := s.kills
	fmt.Fprintf(w, "\nground truth: %d gun kills with no penetration, at the kill tick:\n", k.n)
	fmt.Fprintf(w, "  mesh los (head/chest/pelvis) %d, with feet/shoulders %d, spotted %d, in fov %d\n", k.meshLos, k.meshWider, k.spot, k.inFov)
	fmt.Fprintf(w, "  true at a sample within 250 ms before the kill: %s %d, spotted %d\n", signalNames[headline], k.meshRecent, k.spotRecent)
	fmt.Fprintf(w, "  kill event says through smoke %d, smoke heuristic says %d, both %d\n", k.smokeEvt, k.smokeHeur, k.smokeBoth)
	fmt.Fprintf(w, "  first sighting to kill, ms (%s): %s (n=%d)\n", signalNames[headline], quantiles(k.leadMesh), len(k.leadMesh))
	fmt.Fprintf(w, "  first sighting to kill, ms (spotted): %s (n=%d)\n", quantiles(k.leadSpot), len(k.leadSpot))
	for _, m := range k.missed {
		fmt.Fprintf(w, "  mesh blocked: %s\n", m)
	}

	for _, kind := range []string{"mesh-only", "spotted-only"} {
		var rs []run
		for _, r := range s.done {
			if r.kind == kind {
				rs = append(rs, r)
			}
		}
		sort.Slice(rs, func(i, j int) bool { return rs[i].end-rs[i].start > rs[j].end-rs[j].start })
		fmt.Fprintf(w, "\nlongest %s runs against %s (%d runs in all):\n", kind, signalNames[headline], len(rs))
		for i, r := range rs {
			if i == *notable {
				break
			}
			fmt.Fprintf(w, "  ticks %d-%d (%.0f ms) %s -> %s dist %.0f fov=%v smoke=%v blind=%v recentLos=%v widerLos=%v eye=(%.0f,%.0f,%.0f) target=(%.0f,%.0f,%.0f)\n",
				r.start, r.end, float64(r.end-r.start+*stride)*tickMs, r.a, r.b, r.dist, r.inFov, r.smoked, r.blind, r.recentLos, r.widerBodyLos,
				r.startA.X, r.startA.Y, r.startA.Z, r.startB.X, r.startB.Y, r.startB.Z)
		}
	}
}
