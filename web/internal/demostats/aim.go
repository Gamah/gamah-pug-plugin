package demostats

import "sort"

// Engagement rules. A sighting is the engine's spotted state turning on for an attacker/enemy pair;
// it ends when the enemy has been out of sight for sightGapMs, or either of them dies. A sighting
// is an engagement only if the attacker fired or did damage during it: an enemy glimpsed across the
// map and ignored says nothing about aim.
const (
	sightGapMs        = 500
	snapLimitMs       = 2000 // a crosshair that takes longer than this to arrive was not snapping
	placementLimitDeg = 90   // an enemy first seen further off-axis than this was off screen
)

type engagement struct {
	a, v      int
	weapon    Weapon // the attacker's weapon when the sighting began
	start     int
	lastSeen  int
	placement float64 // degrees off the enemy at the start
	firstOn   int     // tick the crosshair first reached the body; 0 for never
	onTicks   int     // ticks on the body after firstOn, while the enemy was visible
	visTicks  int     // visible ticks after firstOn
}

func analyzeAim(t *Timeline, live []Round, stats []*PlayerStats) {
	gap := t.Ticks(sightGapMs)
	shotsBy := map[int][]int{}
	for _, s := range t.Shots {
		shotsBy[s.Player] = append(shotsBy[s.Player], s.Tick)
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

	finish := func(e *engagement) {
		hurt := firstHurt(e.a, e.v, e.start, e.lastSeen+gap)
		if hurt == 0 && !fired(e.a, e.start, e.lastSeen) {
			return
		}
		stats[e.a].add(e.weapon, func(s *Counts) {
			s.Engagements++
			if e.placement <= placementLimitDeg {
				s.CrosshairDegSum += e.placement
				s.CrosshairN++
			}
			if e.firstOn > 0 && t.Ms(e.firstOn-e.start) <= snapLimitMs {
				s.SnapMsSum += t.Ms(e.firstOn - e.start)
				s.SnapN++
			}
			if hurt > 0 {
				s.TTDMsSum += t.Ms(hurt - e.start)
				s.TTDN++
			}
			s.TrackOn += e.onTicks
			s.TrackTicks += e.visTicks
		})
	}

	for _, r := range live {
		open := map[[2]int]*engagement{}
		for fi := sort.Search(len(t.Frames), func(i int) bool { return t.Frames[i].Tick >= r.Start }); fi < len(t.Frames) && t.Frames[fi].Tick <= r.End; fi++ {
			f := &t.Frames[fi]
			for a, sa := range f.Samples {
				for v, sv := range f.Samples {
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
					seen := sv.SpottedBy&(1<<uint(a)) != 0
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
						e = &engagement{a: a, v: v, weapon: sa.Weapon, start: f.Tick, placement: AngleDeg(dir, sv.Eye.Sub(sa.Eye))}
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
