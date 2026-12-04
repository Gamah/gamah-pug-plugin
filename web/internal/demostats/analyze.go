package demostats

import (
	"sort"

	"github.com/Gamah/gamah-pug-plugin/web/internal/visibility"
)

// The window in which a death counts as traded, and a kill as a trade.
const tradeWindowMs = 5000

// Analyze computes every stat over the live rounds of a timeline. floors are the per-weapon
// inaccuracy floors known from earlier demos, and may be nil. mesh is the map's line-of-sight mesh,
// and may be nil: sightings then come from the engine's spotted flag alone.
func Analyze(t *Timeline, floors map[uint32]float64, mesh *visibility.Mesh) *Result {
	live := LiveRounds(t.Rounds, t.MatchStarts)
	res := &Result{Map: t.Map, TickRate: t.TickRate, WeaponNames: t.WeaponNames}

	stats := make([]*PlayerStats, len(t.Players))
	for i, p := range t.Players {
		stats[i] = &PlayerStats{SteamID: p.SteamID, Name: p.Name}
	}

	for n, r := range live {
		res.Rounds = append(res.Rounds, RoundResult{Number: n + 1, Winner: r.Winner, EndKind: r.EndKind})
		res.PlayerRounds = append(res.PlayerRounds, analyzeRound(t, n+1, r, stats)...)
	}

	inLive := func(tick int) bool { return roundAt(live, tick) >= 0 }
	botRound := map[int]bool{}
	for _, tick := range t.BotTicks {
		if i := roundAt(live, tick); i >= 0 {
			botRound[i] = true
		}
	}
	res.BotRounds = len(botRound)
	analyzeAim(t, live, stats, mesh)
	res.Floors = analyzeShots(t, inLive, stats, floors)

	for _, s := range stats {
		if s.Rounds > 0 {
			res.Players = append(res.Players, s)
		}
	}
	sort.Slice(res.Players, func(i, j int) bool { return res.Players[i].Kills > res.Players[j].Kills })
	return res
}

// frameAt is the last recorded frame at or before tick, or nil.
func frameAt(t *Timeline, tick int) *Frame {
	i := sort.Search(len(t.Frames), func(i int) bool { return t.Frames[i].Tick > tick })
	if i == 0 {
		return nil
	}
	return &t.Frames[i-1]
}

func sample(f *Frame, player int) (Sample, bool) {
	if f == nil || player < 0 || player >= len(f.Samples) {
		return Sample{}, false
	}
	return f.Samples[player], true
}

// analyzeRound does the event-only stats for one live round and returns each participant's line.
func analyzeRound(t *Timeline, number int, r Round, stats []*PlayerStats) []PlayerRound {
	// Who played the round, and on which side: the first frame of the round, which is the first tick
	// after freeze time, since frames skip freeze time.
	first := sort.Search(len(t.Frames), func(i int) bool { return t.Frames[i].Tick >= r.Start })
	if first == len(t.Frames) || t.Frames[first].Tick > r.End {
		return nil
	}
	side := map[int]Side{}
	alive := map[Side]map[int]bool{SideT: {}, SideCT: {}}
	for i, s := range t.Frames[first].Samples {
		if s.Side == SideNone || !s.Alive {
			continue
		}
		side[i] = s.Side
		alive[s.Side][i] = true
	}
	lines := map[int]*PlayerRound{}
	order := []int{}
	for i, sd := range side {
		lines[i] = &PlayerRound{Round: number, SteamID: t.Players[i].SteamID, Side: sd}
		order = append(order, i)
		stats[i].Rounds++
	}
	sort.Ints(order)
	enemies := func(a, b int) bool {
		sa, okA := side[a]
		sb, okB := side[b]
		return okA && okB && sa != sb
	}

	within := func(tick int) bool { return tick >= r.Start && tick <= r.End }
	window := t.Ticks(tradeWindowMs)
	opened := false
	type death struct{ tick, victim, killer int }
	var deaths []death

	for _, k := range t.Kills {
		if !within(k.Tick) {
			continue
		}
		v, ok := lines[k.Victim]
		if !ok {
			continue
		}
		v.Died = true
		stats[k.Victim].Deaths++
		delete(alive[side[k.Victim]], k.Victim)

		if k.Killer >= 0 && enemies(k.Killer, k.Victim) {
			kl := lines[k.Killer]
			kl.Kills++
			stats[k.Killer].add(k.Weapon, func(c *Counts) {
				c.Kills++
				if k.Headshot {
					c.Headshots++
				}
			})
			if !opened {
				opened = true
				kl.Opening, v.Opening = 1, -1
				stats[k.Killer].OpeningKills++
				stats[k.Victim].OpeningDeaths++
			}
			// A trade: this victim killed one of the killer's teammates within the window.
			for _, d := range deaths {
				if d.killer == k.Victim && k.Tick-d.tick <= window && side[d.victim] == side[k.Killer] {
					stats[k.Killer].TradeKills++
					if !lines[d.victim].Traded {
						lines[d.victim].Traded = true
						stats[d.victim].TradedDeaths++
					}
				}
			}
		}
		if k.Assister >= 0 && enemies(k.Assister, k.Victim) {
			if a, ok := lines[k.Assister]; ok {
				a.Assists++
				stats[k.Assister].Assists++
				if k.FlashAssist {
					stats[k.Assister].FlashAssists++
				}
			}
		}
		deaths = append(deaths, death{k.Tick, k.Victim, k.Killer})

		// A clutch starts the moment a side is down to one player with enemies still standing.
		for _, sd := range []Side{SideT, SideCT} {
			other := SideCT
			if sd == SideCT {
				other = SideT
			}
			if len(alive[sd]) == 1 && len(alive[other]) > 0 {
				for last := range alive[sd] {
					if lines[last].Clutch == 0 {
						lines[last].Clutch = len(alive[other])
					}
				}
			}
		}
	}

	for _, h := range t.Hurts {
		if !within(h.Tick) || h.Attacker < 0 || !enemies(h.Attacker, h.Victim) {
			continue
		}
		lines[h.Attacker].Damage += h.Damage
		stats[h.Attacker].add(h.Weapon, func(c *Counts) { c.Damage += h.Damage })
		if h.Weapon.Class == ClassGrenade {
			stats[h.Attacker].UtilDamage += h.Damage
		}
	}
	for _, f := range t.Flashes {
		if within(f.Tick) && f.Attacker >= 0 && enemies(f.Attacker, f.Victim) {
			stats[f.Attacker].EnemiesFlashed++
			stats[f.Attacker].FlashSeconds += f.Seconds
		}
	}

	out := make([]PlayerRound, 0, len(order))
	for _, i := range order {
		l := lines[i]
		l.KAST = l.Kills > 0 || l.Assists > 0 || !l.Died || l.Traded
		if l.KAST {
			stats[i].KASTRounds++
		}
		if l.Kills >= 2 && l.Kills <= 5 {
			stats[i].Multi[l.Kills]++
		}
		if l.Clutch > 0 {
			stats[i].ClutchesPlayed++
			if r.Winner == l.Side {
				l.ClutchOK = true
				stats[i].ClutchesWon++
			}
		}
		out = append(out, *l)
	}
	return out
}
