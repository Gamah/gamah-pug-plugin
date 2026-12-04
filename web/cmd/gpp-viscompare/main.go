// gpp-viscompare checks a map's mesh against a demo: the sight rule the stats use, taken apart and
// set beside the engine's networked spotted flag, over the live rounds of the match.
//
//	gpp-viscompare -demo match.dem -mesh de_dust2.mesh
//
// It reads the demo with demostats.Parse, so players are resolved exactly as the stats resolve them.
// What it reports, and what each part says about the mesh:
//
//   - agreement per (spotter, enemy, tick): the mesh signal against the flag.
//   - onset: in each sighting, how much later the flag rose than the mesh line. This is how much
//     earlier the stats now start a reaction clock than the flag alone would.
//   - kills: a gun kill that penetrated nothing had a clear line. The share the mesh calls blocked
//     is the mesh's error rate where a fake wall would hurt; the blocked ones are listed to look at.
//   - mesh-only runs: the mesh saw, the flag never did. A long one at close range is a wall the mesh
//     is missing.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"sort"
	"time"

	"github.com/Gamah/gamah-pug-plugin/web/internal/demostats"
	"github.com/Gamah/gamah-pug-plugin/web/internal/visibility"
)

var (
	demoPath = flag.String("demo", "", "demo file")
	meshPath = flag.String("mesh", "", "mesh from gpp-mesh")
	notable  = flag.Int("notable", 8, "how many blocked kills and mesh-only runs to list")
)

const gapMs = 500 // the stats' sighting gap

type matrix struct{ both, onlyMesh, onlySpot, neither int }

func (m *matrix) add(mesh, spot bool) {
	switch {
	case mesh && spot:
		m.both++
	case mesh:
		m.onlyMesh++
	case spot:
		m.onlySpot++
	default:
		m.neither++
	}
}

func (m matrix) print(name string) {
	n := float64(max(m.both+m.onlyMesh+m.onlySpot+m.neither, 1))
	fmt.Printf("  %-22s both %6.2f%%  mesh-only %6.2f%%  spotted-only %6.2f%% | P(spot|mesh) %.3f  P(mesh|spot) %.3f\n",
		name, 100*float64(m.both)/n, 100*float64(m.onlyMesh)/n, 100*float64(m.onlySpot)/n,
		float64(m.both)/float64(max(m.both+m.onlyMesh, 1)), float64(m.both)/float64(max(m.both+m.onlySpot, 1)))
}

// episode is one pair's sighting under the stats' rule.
type episode struct {
	open                 bool
	last                 int
	firstMesh, firstSpot int // -1 for never
}

type run struct {
	a, b       int
	start, end int
	dist       float64
}

func pct(q float64, xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	return xs[min(len(xs)-1, int(q*float64(len(xs))))]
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
	f, err := os.Open(*demoPath)
	if err != nil {
		log.Fatal(err)
	}
	t, err := demostats.Parse(f)
	f.Close()
	if err != nil {
		log.Fatal(err)
	}
	parsed := time.Since(t0)
	sg := demostats.NewSighter(t, mesh)
	live := demostats.LiveRounds(t.Rounds, t.MatchStarts)
	name := func(i int) string { return t.Players[i].Name }
	gap := t.Ticks(gapMs)

	var los, losFov, meshSig matrix
	var onMs []float64
	meshOnlyEps, spotOnlyEps, pairTicks := 0, 0, 0
	var runs []run
	for _, r := range live {
		eps := map[[2]int]*episode{}
		open := map[[2]int]*run{}
		closeEp := func(e *episode) {
			switch {
			case e.firstMesh >= 0 && e.firstSpot >= 0:
				onMs = append(onMs, t.Ms(e.firstSpot-e.firstMesh))
			case e.firstMesh >= 0:
				meshOnlyEps++
			case e.firstSpot >= 0:
				spotOnlyEps++
			}
			e.open = false
		}
		lo := sort.Search(len(t.Frames), func(i int) bool { return t.Frames[i].Tick >= r.Start })
		for fi := lo; fi < len(t.Frames) && (r.End == 0 || t.Frames[fi].Tick <= r.End); fi++ {
			fr := &t.Frames[fi]
			for a := range fr.Samples {
				sa := &fr.Samples[a]
				for v := range fr.Samples {
					sv := &fr.Samples[v]
					k := [2]int{a, v}
					if !sa.Alive || !sv.Alive || sa.Side == demostats.SideNone || sv.Side == demostats.SideNone || sa.Side == sv.Side {
						if e := eps[k]; e != nil && e.open {
							closeEp(e)
						}
						if rn := open[k]; rn != nil {
							runs = append(runs, *rn)
							delete(open, k)
						}
						continue
					}
					pairTicks++
					l, fov, flashed, smoked := sg.Parts(fr.Tick, a, sa, sv)
					spot := sv.SpottedBy&(1<<uint(a)) != 0
					m := l && fov && !flashed && !smoked
					los.add(l, spot)
					losFov.add(l && fov, spot)
					meshSig.add(m, spot)

					e := eps[k]
					if e == nil {
						e = &episode{}
						eps[k] = e
					}
					if e.open && !m && !spot && fr.Tick-e.last > gap {
						closeEp(e)
					}
					if m || spot {
						if !e.open {
							*e = episode{open: true, firstMesh: -1, firstSpot: -1}
						}
						e.last = fr.Tick
						if m && e.firstMesh < 0 {
							e.firstMesh = fr.Tick
						}
						if spot && e.firstSpot < 0 {
							e.firstSpot = fr.Tick
						}
					}

					rn := open[k]
					if m && !spot {
						if rn == nil {
							rn = &run{a: a, b: v, start: fr.Tick, dist: sv.Eye.Sub(sa.Eye).Norm()}
							open[k] = rn
						}
						rn.end = fr.Tick
					} else if rn != nil {
						runs = append(runs, *rn)
						delete(open, k)
					}
				}
			}
		}
		for _, e := range eps {
			if e.open {
				closeEp(e)
			}
		}
		for _, rn := range open {
			runs = append(runs, *rn)
		}
	}

	// Kills: the frame before the kill tick, while the victim was still alive.
	inLive := func(tick int) bool {
		for _, r := range live {
			if tick >= r.Start && (r.End == 0 || tick <= r.End) {
				return true
			}
		}
		return false
	}
	var kn, kLos, kFov, kSpot, kSeen, kSmokeEvt, kSmokeOurs, kSmokeBoth int
	var blocked []string
	for _, k := range t.Kills {
		if k.Killer < 0 || k.Penetrated > 0 || !k.Weapon.Gun() || !inLive(k.Tick) {
			continue
		}
		i := sort.Search(len(t.Frames), func(i int) bool { return t.Frames[i].Tick >= k.Tick }) - 1
		if i < 0 || k.Killer >= len(t.Frames[i].Samples) || k.Victim >= len(t.Frames[i].Samples) {
			continue
		}
		fr := &t.Frames[i]
		sa, sv := &fr.Samples[k.Killer], &fr.Samples[k.Victim]
		if !sa.Alive || !sv.Alive {
			continue
		}
		kn++
		l, fov, _, smoked := sg.Parts(fr.Tick, k.Killer, sa, sv)
		if l {
			kLos++
		} else if len(blocked) < *notable {
			blocked = append(blocked, fmt.Sprintf("tick %d %s -> %s dist %.0f eye=(%.0f,%.0f,%.0f) victim=(%.0f,%.0f,%.0f)",
				k.Tick, name(k.Killer), name(k.Victim), sv.Eye.Sub(sa.Eye).Norm(), sa.Eye.X, sa.Eye.Y, sa.Eye.Z, sv.Origin.X, sv.Origin.Y, sv.Origin.Z))
		}
		if fov {
			kFov++
		}
		if sv.SpottedBy&(1<<uint(k.Killer)) != 0 {
			kSpot++
		}
		if sg.Seen(fr.Tick, k.Killer, k.Victim, sa, sv) {
			kSeen++
		}
		if k.ThroughSmoke {
			kSmokeEvt++
		}
		if smoked {
			kSmokeOurs++
		}
		if smoked && k.ThroughSmoke {
			kSmokeBoth++
		}
	}

	fmt.Printf("%s: %d live rounds, %d pair-ticks, mesh %d tris; %.1fs parse, %.1fs total\n",
		t.Map, len(live), pairTicks, mesh.Triangles(), parsed.Seconds(), time.Since(t0).Seconds())
	fmt.Println("\nagreement with the spotted flag, per (spotter, enemy, tick):")
	los.print("los")
	losFov.print("los+fov")
	meshSig.print("los+fov-flash-smoke")

	sort.Float64s(onMs)
	fmt.Printf("\nsightings: %d with both, %d mesh only, %d flag only\n", len(onMs), meshOnlyEps, spotOnlyEps)
	fmt.Printf("  flag rose after the mesh by, ms: p10 %.0f  p25 %.0f  median %.0f  p75 %.0f  p90 %.0f\n",
		pct(.1, onMs), pct(.25, onMs), pct(.5, onMs), pct(.75, onMs), pct(.9, onMs))

	fmt.Printf("\nclean gun kills: %d\n", kn)
	fmt.Printf("  at the tick before: mesh los %d  in fov %d  spotted %d  seen by the stats' rule %d\n", kLos, kFov, kSpot, kSeen)
	fmt.Printf("  through smoke: the engine says %d, our cloud model %d, both %d\n", kSmokeEvt, kSmokeOurs, kSmokeBoth)
	for _, b := range blocked {
		fmt.Println("  mesh blocked: " + b)
	}

	sort.Slice(runs, func(i, j int) bool { return runs[i].end-runs[i].start > runs[j].end-runs[j].start })
	fmt.Printf("\nlongest mesh-only runs (%d in all):\n", len(runs))
	for _, rn := range runs[:min(len(runs), *notable)] {
		fmt.Printf("  ticks %d-%d (%.0f ms) %s -> %s dist %.0f\n", rn.start, rn.end, t.Ms(rn.end-rn.start), name(rn.a), name(rn.b), rn.dist)
	}
}
