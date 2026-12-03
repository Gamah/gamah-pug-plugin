package demostats

import (
	"math"
	"sort"
)

// Accuracy is judged by the engine's own per-shot inaccuracy, which already includes movement,
// jumping, landing and bloom. Each weapon has a floor - its standing, recovered inaccuracy - and the
// engine hits it exactly whenever nothing is adding to it, so a shot within cleanFactor of the floor
// was not penalised for anything. [SOURCE: measured 2026-12-03 on CS2 1.42.0.1 demos: first shots
// standing still sit at one exact value per weapon, and movement past about 30% of 260 u/s
// multiplies it by 3 to 30.]
const (
	cleanFactor = 1.25

	sprayMinShots = 4
	sprayGapMs    = 250  // longer than any automatic weapon's cycle time
	recoverDeg    = 1.5  // back within this of where the spray started
	recoverPull   = 2.0  // a crosshair that moved less than this during the spray had nothing to recover
	recoverMaxMs  = 1000 // a crosshair not back by then was moved somewhere else on purpose
)

func analyzeShots(t *Timeline, inLive func(int) bool, stats []*PlayerStats, known map[uint32]float64) map[uint32]float64 {
	floors := map[uint32]float64{}
	for d, v := range known {
		floors[d] = v
	}
	for _, s := range t.Shots {
		if !inLive(s.Tick) || !floorShot(s) {
			continue
		}
		if f, ok := floors[s.Weapon.Def]; !ok || s.Inacc < f {
			floors[s.Weapon.Def] = s.Inacc
		}
	}

	byPlayer := map[int][]Shot{}
	for _, s := range t.Shots {
		if !inLive(s.Tick) || !s.Weapon.Gun() {
			continue
		}
		byPlayer[s.Player] = append(byPlayer[s.Player], s)
		if s.Weapon.Class == ClassShotgun {
			continue
		}
		floor, known := floors[s.Weapon.Def]
		known = known && floor > 0
		clean := known && s.Inacc <= floor*cleanFactor
		// Counter-strafing is about the first shot: on the ground, not mid-spray, and for a sniper
		// scoped, since an unscoped sniper is inaccurate standing still.
		first := s.Recoil < 0.5 && s.Ground && (s.Weapon.Class != ClassSniper || s.Scoped)
		stats[s.Player].add(s.Weapon, func(c *Counts) {
			c.Shots++
			if !known {
				return
			}
			c.CleanEligible++
			if clean {
				c.CleanShots++
			}
			if first {
				c.CSEligible++
				if clean {
					c.CSStopped++
				}
			}
		})
	}

	for _, h := range t.Hurts {
		if h.Attacker >= 0 && inLive(h.Tick) && h.Weapon.Gun() && h.Weapon.Class != ClassShotgun {
			stats[h.Attacker].add(h.Weapon, func(c *Counts) { c.Hits++ })
		}
	}

	for p, shots := range byPlayer {
		for _, sp := range Sprays(shots, t.Ticks(sprayGapMs)) {
			ms, rec := recoverSpray(t, p, sp, shots)
			stats[p].add(sp[0].Weapon, func(c *Counts) {
				c.Sprays++
				for _, s := range sp[1:] {
					c.SprayDegSum += AngleDeg(s.Dir, sp[0].Dir)
					c.SprayShots++
				}
				switch rec {
				case recovered:
					c.RecoverMsSum += ms
					c.RecoverN++
				case notRecovered:
					c.RecoverMiss++
				}
			})
		}
	}
	return floors
}

// floorShot is a shot that can set a weapon's floor: standing (not crouched, which is lower),
// on the ground, recovered from any earlier shot, scoped if it is a sniper.
func floorShot(s Shot) bool {
	return s.Weapon.Gun() && s.Weapon.Class != ClassShotgun && s.Ground && !s.Ducking &&
		s.Recoil < 0.5 && (s.Weapon.Class != ClassSniper || s.Scoped)
}

// Sprays splits one player's shots, in order, into sprays: runs of an automatic weapon's shots,
// each following the last within gap ticks with the recoil index still climbing.
func Sprays(shots []Shot, gap int) [][]Shot {
	var out [][]Shot
	start := 0
	flush := func(end int) {
		if end-start >= sprayMinShots && shots[start].Weapon.Automatic() {
			out = append(out, shots[start:end])
		}
	}
	for i := 1; i <= len(shots); i++ {
		if i < len(shots) {
			prev, s := shots[i-1], shots[i]
			if s.Weapon.Def == prev.Weapon.Def && s.Tick-prev.Tick <= gap && s.Recoil > prev.Recoil {
				continue
			}
		}
		flush(i)
		start = i
	}
	return out
}

type recovery uint8

const (
	recoveryUnknown recovery = iota // died or fired again first: says nothing either way
	recovered
	notRecovered
)

// recoverSpray times how long the crosshair takes to come back to where the spray started, for a
// spray where the player pulled against the recoil; one who did not has nothing to come back from.
func recoverSpray(t *Timeline, p int, sp []Shot, all []Shot) (float64, recovery) {
	first, last := sp[0].Tick, sp[len(sp)-1].Tick
	s0, ok := sample(frameAt(t, first), p)
	if !ok {
		return 0, recoveryUnknown
	}
	origin := ViewDir(s0.Pitch, s0.Yaw)
	pulled := false
	for fi := sort.Search(len(t.Frames), func(i int) bool { return t.Frames[i].Tick > first }); fi < len(t.Frames) && t.Frames[fi].Tick <= last; fi++ {
		if s, ok := sample(&t.Frames[fi], p); ok && AngleDeg(ViewDir(s.Pitch, s.Yaw), origin) >= recoverPull {
			pulled = true
			break
		}
	}
	if !pulled {
		return 0, recoveryUnknown
	}
	nextShot := math.MaxInt
	if i := sort.Search(len(all), func(i int) bool { return all[i].Tick > last }); i < len(all) {
		nextShot = all[i].Tick
	}
	limit := last + t.Ticks(recoverMaxMs)
	for fi := sort.Search(len(t.Frames), func(i int) bool { return t.Frames[i].Tick > last }); fi < len(t.Frames); fi++ {
		f := &t.Frames[fi]
		if f.Tick > limit {
			return 0, notRecovered
		}
		s, ok := sample(f, p)
		if !ok || !s.Alive || f.Tick >= nextShot {
			return 0, recoveryUnknown
		}
		if AngleDeg(ViewDir(s.Pitch, s.Yaw), origin) <= recoverDeg {
			return t.Ms(f.Tick - last), recovered
		}
	}
	return 0, recoveryUnknown
}
