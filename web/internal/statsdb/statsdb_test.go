package statsdb

import (
	"path/filepath"
	"testing"

	"github.com/Gamah/gamah-pug-plugin/web/internal/demostats"
)

func result(kills int, spray float64) *demostats.Result {
	p := &demostats.PlayerStats{SteamID: 76561199999999999, Name: "asta", Rounds: 24, Deaths: 10}
	p.Kills, p.SprayDegSum, p.TTDMsSum = kills, spray, 400.5
	p.Multi[3] = 2
	p.Weapons = map[uint32]*demostats.Counts{7: {Kills: kills - 1, SprayDegSum: spray}}
	return &demostats.Result{Map: "de_dust2", Players: []*demostats.PlayerStats{p},
		Rounds:       []demostats.RoundResult{{Number: 1, Winner: demostats.SideCT, EndKind: demostats.EndBomb}},
		PlayerRounds: []demostats.PlayerRound{{Round: 1, SteamID: p.SteamID, Side: demostats.SideT, Kills: 2, KAST: true}},
		WeaponNames:  map[uint32]string{7: "AK-47"}, Floors: map[uint32]float64{7: 0.0064}}
}

func TestStoreAndSumAcrossMatches(t *testing.T) {
	db, err := OpenWrite(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := Store(db, Demo{File: "a.dem", MatchID: 1}, result(20, 3.5)); err != nil {
		t.Fatal(err)
	}
	if err := Store(db, Demo{File: "b.dem", MatchID: 2}, result(10, 1.0)); err != nil {
		t.Fatal(err)
	}
	// Storing a match again replaces it rather than adding to it.
	if err := Store(db, Demo{File: "b.dem", MatchID: 2}, result(10, 1.0)); err != nil {
		t.Fatal(err)
	}

	c, err := Career(db, 76561199999999999)
	if err != nil || c == nil {
		t.Fatal(c, err)
	}
	if c.Matches != 2 || c.Kills != 30 || c.Rounds != 48 || c.Deaths != 20 || c.Multi[3] != 4 ||
		c.SprayDegSum != 4.5 || c.TTDMsSum != 801 {
		t.Fatalf("%+v", c)
	}
	ws, _ := CareerWeapons(db, 76561199999999999)
	if len(ws) != 1 || ws[0].Weapon != 7 || ws[0].Kills != 28 {
		t.Fatalf("%+v", ws)
	}
	rs, _ := Rounds(db, 1)
	if len(rs) != 1 || rs[0].Winner != demostats.SideCT || rs[0].EndKind != demostats.EndBomb {
		t.Fatalf("%+v", rs)
	}
	pr, _ := PlayerRounds(db, 2)
	if len(pr) != 1 || pr[0].Kills != 2 || !pr[0].KAST {
		t.Fatalf("%+v", pr)
	}
	f, _ := Floors(db)
	if f[7] != 0.0064 {
		t.Fatalf("%v", f)
	}
	d, _ := DemoForMatch(db, 2)
	if d == nil || d.Status != StatusOK || d.Rounds != 1 {
		t.Fatalf("%+v", d)
	}
}

func TestSnake(t *testing.T) {
	for in, want := range map[string]string{"TTDMsSum": "ttd_ms_sum", "CSStopped": "cs_stopped",
		"KASTRounds": "kast_rounds", "CrosshairDegSum": "crosshair_deg_sum"} {
		if got := snake(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}
