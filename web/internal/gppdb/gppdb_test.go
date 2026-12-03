package gppdb

import (
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// The schema comes from the writer itself, plugin/Gpp/StatsStore.cs, so a column the plugin renames
// fails here rather than on the site.
func writerDDL(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile("../../../plugin/Gpp/StatsStore.cs")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)PRAGMA journal_mode=WAL;(.*?)"""`).FindSubmatch(src)
	if m == nil {
		t.Fatal("no schema found in StatsStore.cs")
	}
	return string(m[1])
}

const (
	asta = uint64(76561197960265728)
	baz  = uint64(76561199999999999)
)

// Two finished matches and one that never ended, which is what a pug night with a crash looks like.
func seed(t *testing.T, ddl string) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gpp.db")
	w, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		if _, err := w.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(ddl)
	match := func(id int64, mp, t1, t2 string, s1, s2 int, winner, start, end string) {
		exec(`INSERT INTO gpp_matches (matchid, map, team1, team2, score1, score2, winner, started_at, ended_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''))`, id, mp, t1, t2, s1, s2, winner, start, end)
	}
	player := func(id int64, steam uint64, name, team string, k, d, a, dmg, hs, mvp int) {
		exec(`INSERT INTO gpp_players (matchid, steamid64, name, team, kills, deaths, assists, damage, headshots, mvps)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, int64(steam), name, team, k, d, a, dmg, hs, mvp)
	}
	match(1, "de_mirage", "team_Ada", "team_Baz", 13, 11, "team_Ada", "2026-11-01T20:00:00", "2026-11-01T20:48:00")
	player(1, asta, "asta", "team_Ada", 25, 18, 4, 3100, 9, 5)
	player(1, baz, "baz", "team_Baz", 19, 22, 6, 2600, 4, 3)
	match(2, "de_nuke", "team_Cyd", "team_Ada", 8, 13, "team_Ada", "2026-11-01T21:00:00", "2026-11-01T22:00:00")
	player(2, asta, "asta_v2", "team_Cyd", 11, 20, 2, 1800, 3, 1)
	player(2, baz, "baz", "team_Ada", 24, 14, 7, 3300, 11, 6)
	match(3, "cs_office", "team_Dee", "team_Eve", 0, 0, "", "2026-11-01T23:00:00", "")
	w.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestRecentMatchesNewestFirstWithPlayerCounts(t *testing.T) {
	db := seed(t, writerDDL(t))
	ms, err := RecentMatches(db, 10, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 3 || ms[0].ID != 3 || ms[2].ID != 1 {
		t.Fatalf("order: %+v", ms)
	}
	if ms[0].Players != 0 || ms[1].Players != 2 || ms[0].Finished() || !ms[1].Finished() {
		t.Fatalf("players/finished: %+v", ms)
	}
	page, _ := RecentMatches(db, 1, 1, nil)
	if len(page) != 1 || page[0].ID != 2 {
		t.Fatalf("paging: %+v", page)
	}
}

func TestScoreboardAndSteamIDRoundTrip(t *testing.T) {
	db := seed(t, writerDDL(t))
	rows, err := Scoreboard(db, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].SteamID != asta || rows[1].SteamID != baz {
		t.Fatalf("%+v", rows)
	}
}

func TestTotalsCountWinsByTeamAndUseTheLatestName(t *testing.T) {
	db := seed(t, writerDDL(t))
	tot, err := PlayerTotals(db, asta, nil)
	if err != nil || tot == nil {
		t.Fatal(tot, err)
	}
	if tot.Name != "asta_v2" || tot.Matches != 2 || tot.Wins != 1 || tot.Kills != 36 || tot.Damage != 4900 {
		t.Fatalf("%+v", tot)
	}
	if none, _ := PlayerTotals(db, 1, nil); none != nil {
		t.Fatalf("stranger: %+v", none)
	}
	lb, _ := Leaderboard(db, 10, nil)
	if len(lb) != 2 || lb[0].SteamID != baz { // same matches, baz has more kills
		t.Fatalf("%+v", lb)
	}
	pm, _ := PlayerMatches(db, baz, 10, nil)
	if len(pm) != 2 || pm[0].Match.ID != 2 || pm[0].Score.Kills != 24 {
		t.Fatalf("%+v", pm)
	}
}

// The demo column is the plugin's newest; a snapshot from before it must still read.
func TestDemoColumnIsOptional(t *testing.T) {
	ddl := writerDDL(t)
	db := seed(t, ddl)
	if _, err := db.Exec(`SELECT 1`); err != nil {
		t.Fatal(err)
	}
	m, err := GetMatch(db, 1)
	if err != nil || m == nil || m.Demo != "" {
		t.Fatal(m, err)
	}

	old := regexp.MustCompile(`,\s*demo\s+TEXT`).ReplaceAllString(ddl, "")
	if old == ddl {
		t.Fatal("StatsStore.cs has no demo column to strip")
	}
	db = seed(t, old)
	if m, err := GetMatch(db, 2); err != nil || m == nil || m.Map != "de_nuke" {
		t.Fatal(m, err)
	}
}

func TestSkippedMatchesLeaveListsAndTotals(t *testing.T) {
	db := seed(t, writerDDL(t))
	skip := []int64{2}
	if ms, _ := RecentMatches(db, 10, 0, skip); len(ms) != 2 || ms[1].ID != 1 {
		t.Fatalf("%+v", ms)
	}
	if tot, _ := PlayerTotals(db, asta, skip); tot == nil || tot.Matches != 1 {
		t.Fatalf("%+v", tot)
	}
	if pm, _ := PlayerMatches(db, baz, 10, skip); len(pm) != 1 || pm[0].Match.ID != 1 {
		t.Fatalf("%+v", pm)
	}
	if short, _ := ShortHanded(db, 2); len(short) != 1 || short[0] != 3 {
		t.Fatalf("short-handed: %v", short)
	}
}
