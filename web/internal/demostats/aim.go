package demostats

import (
	"sort"

	"github.com/Gamah/gamah-pug-plugin/web/internal/visibility"
)

// Engagement rules. A sighting starts when an attacker can first see an enemy (sight.go); it ends
// when the enemy has been out of sight for sightGapMs, or either of them dies. A sighting is an
// engagement only if the attacker fired or did damage during it: an enemy glimpsed across the map
// and ignored says nothing about aim.
//
// A fight already under way when the enemy came into sight - the attacker hurt them, or fired a
// shot at them, in the sightGapMs before - is an engagement, and its tracking counts, but it is no
// reaction: its snap, time to damage and placement are left out. Without that, a prefire or a spray
// carried round a corner scores a time to damage of a few ticks.
const (
	sightGapMs        = 500
	snapLimitMs       = 2000 // a crosshair that takes longer than this to arrive was not snapping
	ttdLimitMs        = 2000 // damage later than this came from holding an angle, not reacting
	placementLimitDeg = 90   // an enemy first seen further off-axis than this was off screen
	prefireDeg        = 10   // a shot this close to the enemy's chest was fired at them
)

type engagement struct {
	a, v      int
	weapon    Weapon // the attacker's weapon when the sighting began
	start     int
	lastSeen  int
	placement float64 // degrees off the enemy at the start
	underway  bool    // the fight had started before the sighting
	firstOn   int     // tick the crosshair first reached the body; 0 for never
	onTicks   int     // ticks on the body after firstOn, while the enemy was visible
	visTicks  int     // visible ticks after firstOn
}

func analyzeAim(t *Timeline, live []Round, stats []*PlayerStats, mesh *visibility.Mesh) {
	gap := t.Ticks(sightGapMs)
	sg := newSight(t, mesh)
	shotsBy := map[int][]int{}
	shotIdx := map[int][]int{} // player -> indices into t.Shots, in tick order
	for i, s := range t.Shots {
		shotsBy[s.Player] = append(shotsBy[s.Player], s.Tick)
		shotIdx[s.Player] = append(shotIdx[s.Player], i)
	}
	firstHurt := func(a, v, from, to int) int {
		for _, h := range t.Hurts {
			if h.Tick >= from && h.Tick <= to && h.Attacker == a && h.Victim == v {
				return h.Tick
			}
		}
		return 0
	}
	fired := func(a, from, to int) bool {
		ticks := shotsBy[a]
		i := sort.SearchInts(ticks, from)
		return i < len(ticks) && ticks[i] <= to
	}
	// underway: before tick, had a already hurt v, or fired at them?
	underway := func(a, v, tick int, sa, sv *Sample) bool {
		if firstHurt(a, v, tick-gap, tick-1) > 0 {
			return true
		}
		ticks, idx := shotsBy[a], shotIdx[a]
		to := chest(sv).Sub(sa.Eye)
		for i := sort.SearchInts(ticks, tick-gap); i < len(ticks) && ticks[i] <= tick; i++ {
			if AngleDeg(t.Shots[idx[i]].Dir, to) <= prefireDeg {
				return true
			}
		}
		return false
	}

	finish := func(e *engagement) {
		hurt := firstHurt(e.a, e.v, e.start, e.lastSeen+gap)
		if hurt == 0 && !fired(e.a, e.start, e.lastSeen) {
			return
		}
		stats[e.a].add(e.weapon, func(s *Counts) {
			s.Engagements++
			s.TrackOn += e.onTicks
			s.TrackTicks += e.visTicks
			if e.underway {
				return
			}
			if e.placement <= placementLimitDeg {
				s.CrosshairDegSum += e.placement
				s.CrosshairN++
			}
			if e.firstOn > 0 && t.Ms(e.firstOn-e.start) <= snapLimitMs {
				s.SnapMsSum += t.Ms(e.firstOn - e.start)
				s.SnapN++
			}
			if hurt > 0 && t.Ms(hurt-e.start) <= ttdLimitMs {
				s.TTDMsSum += t.Ms(hurt - e.start)
				s.TTDN++
			}
		})
	}

	for _, r := range live {
		open := map[[2]int]*engagement{}
		for fi := sort.Search(len(t.Frames), func(i int) bool { return t.Frames[i].Tick >= r.Start }); fi < len(t.Frames) && t.Frames[fi].Tick <= r.End; fi++ {
			f := &t.Frames[fi]
			for a := range f.Samples {
				sa := &f.Samples[a]
				for v := range f.Samples {
					sv := &f.Samples[v]
					key := [2]int{a, v}
					e := open[key]
					both := sa.Alive && sv.Alive && sa.Side != SideNone && sv.Side != SideNone && sa.Side != sv.Side
					if !both {
						if e != nil {
							finish(e)
							delete(open, key)
						}
						continue
					}
					seen := sg.seen(f.Tick, a, v, sa, sv)
					if e != nil && !seen && f.Tick-e.lastSeen > gap {
						finish(e)
						delete(open, key)
						e = nil
					}
					if !seen {
						continue
					}
					dir := ViewDir(sa.Pitch, sa.Yaw)
					if e == nil {
						e = &engagement{a: a, v: v, weapon: sa.Weapon, start: f.Tick, placement: AngleDeg(dir, sv.Eye.Sub(sa.Eye)),
							underway: underway(a, v, f.Tick, sa, sv)}
						open[key] = e
					}
					e.lastSeen = f.Tick
					on := OnTarget(sa.Eye, dir, sv.Eye)
					if on && e.firstOn == 0 {
						e.firstOn = f.Tick
					}
					if e.firstOn > 0 {
						e.visTicks++
						if on {
							e.onTicks++
						}
					}
				}
			}
		}
		for _, e := range open {
			finish(e)
		}
	}
}
