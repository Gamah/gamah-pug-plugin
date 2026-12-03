// Package gppdb reads the plugin's own database. The writer is the plugin (plugin/Gpp/StatsStore.cs);
// this side never creates a table, never migrates and never writes, so a schema it does not recognise
// is a bug in the pairing rather than something to fix up at read time. The tests build their database
// from StatsStore.cs's own DDL to keep the two honest.
package gppdb

import (
	"database/sql"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	_ "modernc.org/sqlite"
)

// Open opens a gpp.db read-only. Point it at the plugin's stats_snapshot, not the live WAL file: a
// read-only reader of a WAL database still has to create its -shm beside it.
func Open(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?mode=ro&_pragma=busy_timeout(2000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	return db, nil
}

// Match is one row of gpp_matches.
type Match struct {
	ID             int64
	Map            string
	Team1, Team2   string
	Score1, Score2 int
	Winner         string
	StartedAt      string // "s" format UTC, as the plugin writes it
	EndedAt        string // empty while unfinished
	Demo           string // empty if the plugin did not record one, or predates the column
	Players        int
}

// Finished is false for a match that went live and never ended: a real row with no result.
func (m Match) Finished() bool { return m.EndedAt != "" }

// Score is one player's line in one match, as the plugin counted it.
type Score struct {
	SteamID                 uint64
	Name, Team              string
	Kills, Deaths, Assists  int
	Damage, Headshots, Mvps int
}

// Totals is one player across every match.
type Totals struct {
	SteamID                 uint64
	Name                    string
	Matches, Wins           int
	Kills, Deaths, Assists  int
	Damage, Headshots, Mvps int
}

// hasDemo reports whether gpp_matches carries the demo column; a snapshot from an older plugin
// does not.
func hasDemo(db *sql.DB) bool {
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('gpp_matches') WHERE name = 'demo'`).Scan(&n)
	return n > 0
}

func matchColumns(db *sql.DB) string {
	demo := "''"
	if hasDemo(db) {
		demo = "COALESCE(m.demo, '')"
	}
	return `m.matchid, m.map, m.team1, m.team2, m.score1, m.score2, m.winner, m.started_at,
		COALESCE(m.ended_at, ''), ` + demo + `,
		(SELECT COUNT(*) FROM gpp_players p WHERE p.matchid = m.matchid)`
}

func scanMatch(row interface{ Scan(...any) error }, extra ...any) (Match, error) {
	var m Match
	dest := append([]any{&m.ID, &m.Map, &m.Team1, &m.Team2, &m.Score1, &m.Score2, &m.Winner,
		&m.StartedAt, &m.EndedAt, &m.Demo, &m.Players}, extra...)
	return m, row.Scan(dest...)
}

// RecentMatches is newest first by id: matchid is assigned in order, and started_at is only
// second-precision.
func RecentMatches(db *sql.DB, limit, offset int, skip []int64) ([]Match, error) {
	rows, err := db.Query(`SELECT `+matchColumns(db)+` FROM gpp_matches m WHERE 1`+notIn(skip)+`
		ORDER BY m.matchid DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Match
	for rows.Next() {
		m, err := scanMatch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// AllMatches is every match, oldest first: what the demo backfill walks.
func AllMatches(db *sql.DB) ([]Match, error) {
	ms, err := RecentMatches(db, -1, 0, nil)
	for i, j := 0, len(ms)-1; i < j; i, j = i+1, j-1 {
		ms[i], ms[j] = ms[j], ms[i]
	}
	return ms, err
}

// GetMatch is one match, or nil.
func GetMatch(db *sql.DB, id int64) (*Match, error) {
	m, err := scanMatch(db.QueryRow(`SELECT `+matchColumns(db)+` FROM gpp_matches m WHERE m.matchid = ?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// Scoreboard is a match's players as the server would have shown them: by kills, then fewest deaths.
func Scoreboard(db *sql.DB, id int64) ([]Score, error) {
	rows, err := db.Query(`SELECT steamid64, name, team, kills, deaths, assists, damage, headshots, mvps
		FROM gpp_players WHERE matchid = ? ORDER BY kills DESC, deaths ASC, name ASC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Score
	for rows.Next() {
		var s Score
		var steam int64
		if err := rows.Scan(&steam, &s.Name, &s.Team, &s.Kills, &s.Deaths, &s.Assists, &s.Damage,
			&s.Headshots, &s.Mvps); err != nil {
			return nil, err
		}
		s.SteamID = uint64(steam) // stored as the bit pattern; see StatsStore.cs
		out = append(out, s)
	}
	return out, rows.Err()
}

// A win is the player's team matching the winner the plugin wrote; an unfinished match has an empty
// winner, so it counts as played and not as a loss.
const totalsSelect = `SELECT p.steamid64,
		(SELECT p2.name FROM gpp_players p2 WHERE p2.steamid64 = p.steamid64 ORDER BY p2.matchid DESC LIMIT 1),
		COUNT(*), SUM(CASE WHEN m.winner <> '' AND m.winner = p.team THEN 1 ELSE 0 END),
		SUM(p.kills), SUM(p.deaths), SUM(p.assists), SUM(p.damage), SUM(p.headshots), SUM(p.mvps)
	FROM gpp_players p JOIN gpp_matches m ON m.matchid = p.matchid`

func scanTotals(rows *sql.Rows) (Totals, error) {
	var t Totals
	var steam int64
	err := rows.Scan(&steam, &t.Name, &t.Matches, &t.Wins, &t.Kills, &t.Deaths, &t.Assists, &t.Damage,
		&t.Headshots, &t.Mvps)
	t.SteamID = uint64(steam)
	return t, err
}

// PlayerTotals is one player's totals, or nil if they never played.
func PlayerTotals(db *sql.DB, steamID uint64, skip []int64) (*Totals, error) {
	rows, err := db.Query(totalsSelect+` WHERE p.steamid64 = ?`+notIn(skip)+` GROUP BY p.steamid64`, int64(steamID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, rows.Err()
	}
	t, err := scanTotals(rows)
	return &t, err
}

// Leaderboard is everyone by matches played, then kills.
func Leaderboard(db *sql.DB, limit int, skip []int64) ([]Totals, error) {
	rows, err := db.Query(totalsSelect+` WHERE 1`+notIn(skip)+` GROUP BY p.steamid64 ORDER BY COUNT(*) DESC, SUM(p.kills) DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Totals
	for rows.Next() {
		t, err := scanTotals(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// MatchLine is a match with one player's line in it.
type MatchLine struct {
	Match Match
	Score Score
}

// PlayerMatches is the matches one player appeared in, newest first.
func PlayerMatches(db *sql.DB, steamID uint64, limit int, skip []int64) ([]MatchLine, error) {
	rows, err := db.Query(`SELECT `+matchColumns(db)+`,
			p.name, p.team, p.kills, p.deaths, p.assists, p.damage, p.headshots, p.mvps
		FROM gpp_players p JOIN gpp_matches m ON m.matchid = p.matchid
		WHERE p.steamid64 = ?`+notIn(skip)+` ORDER BY m.matchid DESC LIMIT ?`, int64(steamID), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MatchLine
	for rows.Next() {
		s := Score{SteamID: steamID}
		m, err := scanMatch(rows, &s.Name, &s.Team, &s.Kills, &s.Deaths, &s.Assists, &s.Damage,
			&s.Headshots, &s.Mvps)
		if err != nil {
			return nil, err
		}
		out = append(out, MatchLine{m, s})
	}
	return out, rows.Err()
}

// notIn leaves out the matches in skip. They are integers, so they go into the SQL as text.
func notIn(skip []int64) string {
	if len(skip) == 0 {
		return ""
	}
	ids := make([]string, len(skip))
	for i, id := range skip {
		ids[i] = strconv.FormatInt(id, 10)
	}
	return " AND m.matchid NOT IN (" + strings.Join(ids, ",") + ")"
}

// ShortHanded is every match with fewer than min players recorded. GPP writes no row for a bot, so
// these are the bot runs and walk-throughs played before demos could say so.
func ShortHanded(db *sql.DB, min int) ([]int64, error) {
	rows, err := db.Query(`SELECT m.matchid FROM gpp_matches m
		WHERE (SELECT COUNT(*) FROM gpp_players p WHERE p.matchid = m.matchid) < ?`, min)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// Ping proves the database can be read.
func Ping(db *sql.DB) error {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM gpp_matches`).Scan(&n); err != nil {
		return fmt.Errorf("database unreadable: %w", err)
	}
	return nil
}

// TeamLabel drops the plugin's "team_" prefix from a team name.
func TeamLabel(name string) string { return strings.TrimPrefix(name, "team_") }
