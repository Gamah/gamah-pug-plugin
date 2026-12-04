package site

import "github.com/Gamah/gamah-pug-plugin/web/internal/demostats"

// Col is one stat column. Val answers false when there is nothing to show (no engagements, no
// sprays), which renders as a dash rather than a zero that looks like a result.
type Col struct {
	Key, Label, Title string
	Val               func(p *demostats.PlayerStats) (float64, bool)
	Prec              int
	Better            int  // +1 higher is better, -1 lower is better, 0 neither
	Meter             bool // a percentage, drawn with a bar
}

func ratio(a float64, b int) (float64, bool) {
	if b == 0 {
		return 0, false
	}
	return a / float64(b), true
}

func pct(a, b int) (float64, bool) {
	v, ok := ratio(float64(a), b)
	return v * 100, ok
}

func count(f func(p *demostats.PlayerStats) int) func(p *demostats.PlayerStats) (float64, bool) {
	return func(p *demostats.PlayerStats) (float64, bool) { return float64(f(p)), true }
}

// The columns, by key. Titles are the player-facing definitions: keep them in step with
// demostats when a definition changes.
var cols = map[string]Col{
	"k": {Key: "k", Label: "K", Title: "Kills", Val: count(func(p *demostats.PlayerStats) int { return p.Kills }), Better: 1},
	"d": {Key: "d", Label: "D", Title: "Deaths", Val: count(func(p *demostats.PlayerStats) int { return p.Deaths }), Better: -1},
	"a": {Key: "a", Label: "A", Title: "Assists", Val: count(func(p *demostats.PlayerStats) int { return p.Assists }), Better: 1},
	"kd": {Key: "kd", Label: "K/D", Title: "Kills per death", Prec: 2, Better: 1,
		Val: func(p *demostats.PlayerStats) (float64, bool) {
			if p.Deaths == 0 {
				return float64(p.Kills), true
			}
			return ratio(float64(p.Kills), p.Deaths)
		}},
	"adr":  {Key: "adr", Label: "ADR", Title: "Damage per round, over-damage on a kill not counted", Prec: 1, Better: 1, Val: func(p *demostats.PlayerStats) (float64, bool) { return ratio(float64(p.Damage), p.Rounds) }},
	"kast": {Key: "kast", Label: "KAST", Title: "Rounds with a kill, an assist, survival or a traded death", Better: 1, Meter: true, Val: func(p *demostats.PlayerStats) (float64, bool) { return pct(p.KASTRounds, p.Rounds) }},
	"hs":   {Key: "hs", Label: "HS", Title: "Share of kills that were headshots", Better: 1, Meter: true, Val: func(p *demostats.PlayerStats) (float64, bool) { return pct(p.Headshots, p.Kills) }},
	"dmg":  {Key: "dmg", Label: "Damage", Title: "Damage dealt", Val: count(func(p *demostats.PlayerStats) int { return p.Damage }), Better: 1},
	"rounds": {Key: "rounds", Label: "Rounds", Title: "Live rounds played",
		Val: count(func(p *demostats.PlayerStats) int { return p.Rounds })},

	"snap": {Key: "snap", Label: "Snap", Title: "Snap time: from first seeing an enemy to the crosshair reaching their body, ms; not counted for a fight already under way", Better: -1,
		Val: func(p *demostats.PlayerStats) (float64, bool) { return ratio(p.SnapMsSum, p.SnapN) }},
	"ttd": {Key: "ttd", Label: "TTD", Title: "Time to damage: from first seeing an enemy to first damaging them, ms, up to 2 s; not counted for a fight already under way", Better: -1,
		Val: func(p *demostats.PlayerStats) (float64, bool) { return ratio(p.TTDMsSum, p.TTDN) }},
	"xhair": {Key: "xhair", Label: "Crosshair", Title: "Crosshair placement: degrees off the enemy's head at the moment they were first seen; not counted for a fight already under way", Prec: 1, Better: -1,
		Val: func(p *demostats.PlayerStats) (float64, bool) { return ratio(p.CrosshairDegSum, p.CrosshairN) }},
	"track": {Key: "track", Label: "Tracking", Title: "Tracking: share of the time an engaged enemy was visible that the crosshair stayed on their body", Better: 1, Meter: true,
		Val: func(p *demostats.PlayerStats) (float64, bool) { return pct(p.TrackOn, p.TrackTicks) }},
	"spray": {Key: "spray", Label: "Spray", Title: "Spray control: average degrees each shot of a spray left from where the first one went, recoil included", Prec: 2, Better: -1,
		Val: func(p *demostats.PlayerStats) (float64, bool) { return ratio(p.SprayDegSum, p.SprayShots) }},
	"recover": {Key: "recover", Label: "Recovery", Title: "Recoil recovery: after a spray the player pulled against, ms for the crosshair to come back to where the spray started", Better: -1,
		Val: func(p *demostats.PlayerStats) (float64, bool) { return ratio(p.RecoverMsSum, p.RecoverN) }},
	"clean": {Key: "clean", Label: "Clean", Title: "Clean shots: share of shots fired at the gun's best accuracy, not spoiled by moving, jumping or spraying", Better: 1, Meter: true,
		Val: func(p *demostats.PlayerStats) (float64, bool) { return pct(p.CleanShots, p.CleanEligible) }},
	"cs": {Key: "cs", Label: "Counter-strafe", Title: "Counter-strafe: share of first shots on the ground fired with no movement penalty", Better: 1, Meter: true,
		Val: func(p *demostats.PlayerStats) (float64, bool) { return pct(p.CSStopped, p.CSEligible) }},
	"acc": {Key: "acc", Label: "Accuracy", Title: "Shots that hit a player, shotguns excluded", Better: 1, Meter: true,
		Val: func(p *demostats.PlayerStats) (float64, bool) { return pct(p.Hits, p.Shots) }},
	"shots": {Key: "shots", Label: "Shots", Title: "Shots fired, shotguns excluded", Val: count(func(p *demostats.PlayerStats) int { return p.Shots })},
	"eng":   {Key: "eng", Label: "Duels", Title: "Engagements: enemies seen and then shot at or damaged", Val: count(func(p *demostats.PlayerStats) int { return p.Engagements })},

	"ok": {Key: "ok", Label: "Opening K", Title: "First kill of the round", Better: 1, Val: count(func(p *demostats.PlayerStats) int { return p.OpeningKills })},
	"od": {Key: "od", Label: "Opening D", Title: "First death of the round", Better: -1, Val: count(func(p *demostats.PlayerStats) int { return p.OpeningDeaths })},
	"tk": {Key: "tk", Label: "Trades", Title: "Kills avenging a teammate within 5 s", Better: 1, Val: count(func(p *demostats.PlayerStats) int { return p.TradeKills })},
	"td": {Key: "td", Label: "Traded", Title: "Deaths a teammate avenged within 5 s", Val: count(func(p *demostats.PlayerStats) int { return p.TradedDeaths })},
	"cw": {Key: "cw", Label: "Clutches", Title: "Rounds won as the last player alive", Better: 1, Val: count(func(p *demostats.PlayerStats) int { return p.ClutchesWon })},
	"cp": {Key: "cp", Label: "of", Title: "Rounds left as the last player alive against at least one enemy", Val: count(func(p *demostats.PlayerStats) int { return p.ClutchesPlayed })},
	"2k": {Key: "2k", Label: "2K", Title: "Rounds with two kills", Better: 1, Val: count(func(p *demostats.PlayerStats) int { return p.Multi[2] })},
	"3k": {Key: "3k", Label: "3K", Title: "Rounds with three kills", Better: 1, Val: count(func(p *demostats.PlayerStats) int { return p.Multi[3] })},
	"4k": {Key: "4k", Label: "4K", Title: "Rounds with four kills", Better: 1, Val: count(func(p *demostats.PlayerStats) int { return p.Multi[4] })},
	"5k": {Key: "5k", Label: "Ace", Title: "Rounds with five kills", Better: 1, Val: count(func(p *demostats.PlayerStats) int { return p.Multi[5] })},
	"util": {Key: "util", Label: "Util dmg", Title: "Damage from HE grenades and fire, per round", Prec: 1, Better: 1,
		Val: func(p *demostats.PlayerStats) (float64, bool) { return ratio(float64(p.UtilDamage), p.Rounds) }},
	"fa": {Key: "fa", Label: "Flash assists", Title: "Kills on an enemy you had flashed", Better: 1, Val: count(func(p *demostats.PlayerStats) int { return p.FlashAssists })},
	"ef": {Key: "ef", Label: "Flashed", Title: "Enemies flashed", Better: 1, Val: count(func(p *demostats.PlayerStats) int { return p.EnemiesFlashed })},
}

func pick(keys ...string) []Col {
	out := make([]Col, len(keys))
	for i, k := range keys {
		out[i] = cols[k]
	}
	return out
}

var (
	overviewCols = pick("k", "d", "a", "kd", "adr", "kast", "hs")
	aimCols      = pick("snap", "ttd", "xhair", "track", "spray", "recover", "clean", "cs", "acc")
	duelCols     = pick("ok", "od", "tk", "td", "cw", "cp", "2k", "3k", "4k", "5k", "util", "fa", "ef")
	gunCols      = pick("k", "hs", "dmg", "shots", "acc", "eng", "snap", "ttd", "spray", "clean", "cs")
	careerCols   = pick("kd", "adr", "kast", "hs", "snap", "ttd", "xhair", "spray", "cs")
)
