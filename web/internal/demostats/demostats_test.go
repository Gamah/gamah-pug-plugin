package demostats

import (
	"math"
	"testing"

	"github.com/golang/geo/r3"
)

func TestLiveRoundsKeepsOnlyRoundsAfterTheLastMatchStart(t *testing.T) {
	rounds := []Round{
		{Start: 100, End: 0},                    // draft warmup, never ended
		{Start: 1000, End: 2000},                // knife round: not warmup, but before go-live
		{Start: 2001, End: 0, Warmup: true},     // ready warmup
		{Start: 3000, End: 4000, Winner: SideT}, // round 1
		{Start: 4500, End: 5000, Winner: SideCT},
		{Start: 5500, End: 0}, // cut off by the end of the recording
	}
	live := LiveRounds(rounds, []int{100, 950, 2990, 2990})
	if len(live) != 2 || live[0].Start != 3000 || live[1].Start != 4500 {
		t.Fatalf("%+v", live)
	}
}

func TestViewDirAndAngles(t *testing.T) {
	ahead := ViewDir(0, 0)
	if math.Abs(ahead.X-1) > 1e-9 {
		t.Fatal(ahead)
	}
	if down := ViewDir(90, 0); down.Z > -0.999 {
		t.Fatalf("positive pitch should look down: %v", down)
	}
	if a := AngleDeg(ViewDir(0, 0), ViewDir(0, 10)); math.Abs(a-10) > 1e-6 {
		t.Fatal(a)
	}
	eye := r3.Vector{}
	target := r3.Vector{X: 1000}
	if !OnTarget(eye, ViewDir(0, 0), target) {
		t.Fatal("dead on should be on target")
	}
	// 1000 units away, 1 degree off is ~17 units: off the body.
	if OnTarget(eye, ViewDir(0, 1), target) {
		t.Fatal("1 degree at 1000 units is a miss")
	}
	// Aiming at the chest, below the eye, is still on the body.
	if !OnTarget(eye, r3.Vector{X: 1000, Z: -20}, target) {
		t.Fatal("chest should count")
	}
	if OnTarget(eye, ViewDir(0, 180), target) {
		t.Fatal("a target behind is never on target")
	}
}

func ak(tick int, recoil float64) Shot {
	return Shot{Tick: tick, Weapon: Weapon{Def: 7, Class: ClassRifle}, Recoil: recoil, Dir: ViewDir(0, 0)}
}

func TestSpraysSplitOnGapsResetsAndWeapons(t *testing.T) {
	shots := []Shot{
		ak(0, 0), ak(6, 1), ak(12, 2), ak(18, 3), ak(24, 4), // a five-shot spray
		ak(100, 0), ak(106, 1), // a burst: too short
		ak(200, 0), ak(206, 1), ak(212, 2), ak(218, 0), ak(224, 1), // reset mid-run: two short runs
	}
	deagle := Shot{Tick: 300, Weapon: Weapon{Def: 1, Class: ClassPistol}}
	shots = append(shots, deagle, deagle, deagle, deagle)
	sp := Sprays(shots, 16)
	if len(sp) != 1 || len(sp[0]) != 5 {
		t.Fatalf("%d sprays: %+v", len(sp), sp)
	}
}

// Two on each side. CT a opens on T c, T d trades c's death by killing a, which leaves b and d in a
// 1v1 that b wins.
func TestRoundStatsOpeningTradeClutchKAST(t *testing.T) {
	tl := &Timeline{TickRate: 64,
		Players: []Player{{0, 1, "a"}, {1, 2, "b"}, {2, 3, "c"}, {3, 4, "d"}},
		Rounds:  []Round{{Start: 100, End: 2000, Winner: SideCT, EndKind: EndElimination}},
		Frames: []Frame{{Tick: 100, Samples: []Sample{
			{Alive: true, Side: SideCT}, {Alive: true, Side: SideCT},
			{Alive: true, Side: SideT}, {Alive: true, Side: SideT}}}},
		Kills: []Kill{
			{Tick: 200, Killer: 0, Victim: 2, Assister: -1, Headshot: true},
			{Tick: 300, Killer: 3, Victim: 0, Assister: -1}, // within 5s: a trade
			{Tick: 900, Killer: 1, Victim: 3, Assister: -1},
		},
		Hurts: []Hurt{{Tick: 199, Attacker: 0, Victim: 2, Damage: 100, Weapon: Weapon{Def: 7, Class: ClassRifle}}},
	}
	r := Analyze(tl, nil, nil)
	by := map[uint64]*PlayerStats{}
	for _, p := range r.Players {
		by[p.SteamID] = p
	}
	a, b, c, d := by[1], by[2], by[3], by[4]
	if a.OpeningKills != 1 || c.OpeningDeaths != 1 || a.Headshots != 1 || a.Damage != 100 {
		t.Fatalf("opening: %+v", a)
	}
	if d.TradeKills != 1 || c.TradedDeaths != 1 || a.TradedDeaths != 0 {
		t.Fatalf("trade: d=%+v", d)
	}
	if b.ClutchesPlayed != 1 || b.ClutchesWon != 1 {
		t.Fatalf("clutch: %+v", b)
	}
	if a.KASTRounds != 1 || c.KASTRounds != 1 || b.KASTRounds != 1 || d.ClutchesWon != 0 {
		t.Fatalf("kast a=%d c=%d b=%d", a.KASTRounds, c.KASTRounds, b.KASTRounds)
	}
	if a.Weapons[7] == nil || a.Weapons[7].Damage != 100 {
		t.Fatalf("per-gun: %+v", a.Weapons)
	}
	if len(r.Rounds) != 1 || len(r.PlayerRounds) != 4 {
		t.Fatalf("%+v", r.Rounds)
	}
}

// Attacker 0 sees enemy 1 at tick 1000 ten degrees off, swings on over 16 ticks (250ms), and hits
// at tick 1032 (500ms).
func TestEngagementSnapTTDAndPlacement(t *testing.T) {
	tl := &Timeline{TickRate: 64, Players: []Player{{0, 1, "a"}, {1, 2, "b"}},
		Rounds: []Round{{Start: 900, End: 3000}}}
	rifle := Weapon{Def: 7, Class: ClassRifle}
	for tick := 900; tick <= 1100; tick++ {
		yaw := 10.0
		if tick >= 1000 {
			yaw = math.Max(0, 10-float64(tick-1000)*10/16)
		}
		spotted := uint64(0)
		if tick >= 1000 {
			spotted = 1 // spotted by player 0
		}
		tl.Frames = append(tl.Frames, Frame{Tick: tick, Samples: []Sample{
			{Alive: true, Side: SideCT, Eye: r3.Vector{}, Yaw: yaw, Weapon: rifle},
			{Alive: true, Side: SideT, Eye: r3.Vector{X: 1000}, SpottedBy: spotted},
		}})
	}
	tl.Hurts = []Hurt{{Tick: 1032, Attacker: 0, Victim: 1, Damage: 27, Weapon: rifle}}
	r := Analyze(tl, nil, nil)
	a := r.Players[0]
	if a.SteamID != 1 {
		a = r.Players[1]
	}
	if a.Engagements != 1 || a.CrosshairN != 1 || math.Abs(a.CrosshairDegSum-10) > 0.01 {
		t.Fatalf("placement: %+v", a.Counts)
	}
	if a.SnapN != 1 || a.SnapMsSum < 200 || a.SnapMsSum > 260 {
		t.Fatalf("snap: %v", a.SnapMsSum)
	}
	if a.TTDN != 1 || a.TTDMsSum != 500 {
		t.Fatalf("ttd: %v", a.TTDMsSum)
	}
	if a.TrackTicks == 0 || a.TrackOn != a.TrackTicks {
		t.Fatalf("tracking %d/%d", a.TrackOn, a.TrackTicks)
	}
	if a.Weapons[7] == nil || a.Weapons[7].Engagements != 1 {
		t.Fatalf("per-gun engagement: %+v", a.Weapons)
	}
}

func TestCleanShotsAndCounterStrafeUseTheWeaponFloor(t *testing.T) {
	tl := &Timeline{TickRate: 64, Players: []Player{{0, 1, "a"}},
		Rounds: []Round{{Start: 0, End: 10000}},
		Frames: []Frame{{Tick: 0, Samples: []Sample{{Alive: true, Side: SideCT}}}}}
	rifle := Weapon{Def: 7, Class: ClassRifle}
	tl.Shots = []Shot{
		{Tick: 10, Weapon: rifle, Inacc: 0.0064, Ground: true},           // standing: sets the floor, clean
		{Tick: 200, Weapon: rifle, Inacc: 0.18, Ground: true},            // running: not stopped
		{Tick: 400, Weapon: rifle, Inacc: 0.007, Ground: true},           // stopped
		{Tick: 600, Weapon: rifle, Inacc: 0.05, Ground: true, Recoil: 3}, // mid-spray: clean? no; not a first shot
	}
	r := Analyze(tl, nil, nil)
	a := r.Players[0]
	if a.Shots != 4 || a.CleanEligible != 4 || a.CleanShots != 2 || a.CSEligible != 3 || a.CSStopped != 2 {
		t.Fatalf("%+v", a.Counts)
	}
	if r.Floors[7] != 0.0064 {
		t.Fatalf("%v", r.Floors)
	}
}

func TestLinkDemo(t *testing.T) {
	ms := []Candidate{
		{ID: 1, Map: "de_dust2", Team1: "team_moDifyyouRse", Team2: "team_mntLLL", EndedAt: "2026-11-07T03:49:08"},
		{ID: 2, Map: "de_dust2", Team1: "team_moDifyyouRse", Team2: "team_mntLLL", EndedAt: "2026-11-10T03:49:08"},
		{ID: 3, Map: "de_aztec", Team1: "team_Ʀǟ", Team2: "team_σσ", EndedAt: "2026-11-21T01:24:00"},
		{ID: 4, Map: "de_inferno", Team1: "team_A", Team2: "team_B", Demo: "whatever.dem"},
	}
	cases := map[string]int64{
		"20261107-034922_de_dust2_team_moDifyyouRse_vs_team_mntLLL.dem": 1, // nearest of two
		"20261121-012436_de_aztec_team_Ʀǟ_vs_team_σσ.dem":               3,
		"whatever.dem": 4, // recorded by the plugin
		"20261107-034922_de_dust2_team_X_vs_team_Y.dem": 0,
		"auto-20261107-de_dust2.dem":                    0,
	}
	for file, want := range cases {
		if got := LinkDemo(file, ms); got != want {
			t.Errorf("%s: %d, want %d", file, got, want)
		}
	}
}

func TestBotRoundsCountOnlyLiveRounds(t *testing.T) {
	tl := &Timeline{TickRate: 64, Rounds: []Round{{Start: 0, End: 100}, {Start: 200, End: 300}, {Start: 400, End: 500}},
		MatchStarts: []int{150}, BotTicks: []int{50, 250, 260}}
	if r := Analyze(tl, nil, nil); r.BotRounds != 1 || len(r.Rounds) != 2 {
		t.Fatalf("bot rounds %d of %d", r.BotRounds, len(r.Rounds))
	}
}
