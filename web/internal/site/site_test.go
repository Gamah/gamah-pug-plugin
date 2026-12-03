package site

import (
	"database/sql"
	"io"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Gamah/gamah-pug-plugin/web/internal/demostats"
	"github.com/Gamah/gamah-pug-plugin/web/internal/statsdb"
	_ "modernc.org/sqlite"
)

// Every route renders against a match with demo stats, one without, and nothing at all.
func TestEveryPageRenders(t *testing.T) {
	dir := t.TempDir()
	gpp := filepath.Join(dir, "gpp.db")
	g, _ := sql.Open("sqlite", "file:"+gpp)
	for _, q := range []string{
		`CREATE TABLE gpp_matches (matchid INTEGER PRIMARY KEY, map TEXT NOT NULL, team1 TEXT NOT NULL, team2 TEXT NOT NULL,
			score1 INTEGER NOT NULL DEFAULT 0, score2 INTEGER NOT NULL DEFAULT 0, winner TEXT NOT NULL DEFAULT '',
			started_at TEXT NOT NULL, ended_at TEXT, demo TEXT)`,
		`CREATE TABLE gpp_players (matchid INTEGER NOT NULL, steamid64 INTEGER NOT NULL, name TEXT NOT NULL,
			team TEXT NOT NULL DEFAULT '', kills INTEGER NOT NULL DEFAULT 0, deaths INTEGER NOT NULL DEFAULT 0,
			assists INTEGER NOT NULL DEFAULT 0, damage INTEGER NOT NULL DEFAULT 0, headshots INTEGER NOT NULL DEFAULT 0,
			mvps INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (matchid, steamid64))`,
		`INSERT INTO gpp_matches VALUES (1, 'de_dust2', 'team_A', 'team_B', 1, 0, 'team_A', '2026-11-01T20:00:00', '2026-11-01T20:30:00', 'a.dem')`,
		`INSERT INTO gpp_matches VALUES (2, 'de_nuke', 'team_A', 'team_B', 0, 0, '', '2026-11-02T20:00:00', NULL, NULL)`,
		`INSERT INTO gpp_players VALUES (1, 11, '<b>asta</b>', 'team_A', 2, 0, 0, 200, 1, 1)`,
		`INSERT INTO gpp_players VALUES (1, 22, 'baz', 'team_B', 0, 1, 0, 50, 0, 0)`,
		`INSERT INTO gpp_players VALUES (1, 31, 'p31', 'team_A', 0, 0, 0, 0, 0, 0)`,
		`INSERT INTO gpp_players VALUES (1, 32, 'p32', 'team_B', 0, 0, 0, 0, 0, 0)`,
		`INSERT INTO gpp_players VALUES (1, 33, 'p33', 'team_A', 0, 0, 0, 0, 0, 0)`,
		`INSERT INTO gpp_players VALUES (1, 34, 'p34', 'team_B', 0, 0, 0, 0, 0, 0)`,
		`INSERT INTO gpp_players VALUES (2, 11, '<b>asta</b>', 'team_A', 0, 0, 0, 0, 0, 0)`,
	} {
		if _, err := g.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	g.Close()

	stats := filepath.Join(dir, "stats.db")
	sdb, err := statsdb.OpenWrite(stats)
	if err != nil {
		t.Fatal(err)
	}
	a := &demostats.PlayerStats{SteamID: 11, Name: "<b>asta</b>", Rounds: 1, KASTRounds: 1}
	a.Kills, a.Headshots, a.Damage, a.SnapMsSum, a.SnapN, a.CleanShots, a.CleanEligible = 2, 1, 200, 250, 1, 3, 4
	a.Weapons = map[uint32]*demostats.Counts{7: {Kills: 2, Shots: 4}}
	b := &demostats.PlayerStats{SteamID: 22, Name: "baz", Rounds: 1, Deaths: 1}
	err = statsdb.Store(sdb, statsdb.Demo{File: "a.dem", MatchID: 1}, &demostats.Result{Map: "de_dust2",
		Players: []*demostats.PlayerStats{a, b},
		Rounds:  []demostats.RoundResult{{Number: 1, Winner: demostats.SideCT, EndKind: demostats.EndElimination}},
		PlayerRounds: []demostats.PlayerRound{{Round: 1, SteamID: 11, Side: demostats.SideCT, Kills: 2, KAST: true},
			{Round: 1, SteamID: 22, Side: demostats.SideT, Died: true}},
		WeaponNames: map[uint32]string{7: "AK-47"}})
	sdb.Close()
	if err != nil {
		t.Fatal(err)
	}

	for _, statsPath := range []string{stats, ""} {
		s, err := New(gpp, statsPath, dir)
		if err != nil {
			t.Fatal(err)
		}
		h := s.Handler()
		for path, want := range map[string]int{
			"/": 200, "/match/1": 200, "/match/1?tab=aim&sort=snap": 200, "/match/1?tab=duels": 200,
			"/match/1?tab=guns": 200, "/match/1?tab=rounds": 200, "/match/1/player/11": 200, "/match/2": 200,
			"/players": 200, "/players?sort=snap": 200, "/player/11": 200, "/player/11?tab=aim": 200,
			"/player/11?tab=guns": 200, "/player/11?tab=matches": 200, "/demos": 200, "/site.css": 200,
			"/healthz": 200, "/match/3": 404, "/player/99": 404, "/player/x": 404, "/demos/..%2Fgpp.db": 404, "/x": 404,
		} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
			body, _ := io.ReadAll(rec.Body)
			if rec.Code != want && !(path == "/match/1/player/11" && statsPath == "" && rec.Code == 302) {
				t.Errorf("%s (stats %q): %d, want %d", path, statsPath, rec.Code, want)
			}
			if strings.Contains(string(body), "ZgotmplZ") || strings.Contains(string(body), "<b>asta") {
				t.Errorf("%s: unescaped or rejected output", path)
			}
		}
	}
}
