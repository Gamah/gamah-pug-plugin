// Package statsdb is the demo parser's own database: per-player and per-gun stats, rounds and each
// demo's parse status. gpp-demostats is its only writer; the site opens it read-only. It is a separate
// file from the plugin's gpp.db because two writers on one SQLite file is a failure mode nobody asked
// for, and because every row in here can be rebuilt from the demos.
package statsdb

import (
	"database/sql"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"time"

	"github.com/Gamah/gamah-pug-plugin/web/internal/demostats"
	_ "modernc.org/sqlite"
)

// Version is the analysis version. A demo parsed by an older one is parsed again by the backfill,
// so bump it whenever a stat's definition changes.
const Version = 2

// Demo statuses.
const (
	StatusOK        = "ok"        // stats stored
	StatusMismatch  = "mismatch"  // live rounds disagree with the plugin's score; nothing stored
	StatusUnmatched = "unmatched" // no match in gpp.db fits this file
	StatusStub      = "stub"      // no live rounds at all: a recording that captured nothing
	StatusError     = "error"     // the demo would not parse
	StatusBots      = "bots"      // bots played live rounds: a test run, not a pug; nothing stored
)

func schema() string {
	return `
	CREATE TABLE IF NOT EXISTS demos (
		file      TEXT PRIMARY KEY,
		size      INTEGER NOT NULL,
		matchid   INTEGER,
		status    TEXT    NOT NULL,
		note      TEXT    NOT NULL DEFAULT '',
		version   INTEGER NOT NULL,
		parsed_at TEXT    NOT NULL,
		map       TEXT    NOT NULL DEFAULT '',
		rounds    INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS demos_match ON demos (matchid);
	CREATE TABLE IF NOT EXISTS rounds (
		matchid  INTEGER NOT NULL,
		round    INTEGER NOT NULL,
		winner   INTEGER NOT NULL, -- 1 T, 2 CT
		end_kind INTEGER NOT NULL, -- demostats.EndKind
		PRIMARY KEY (matchid, round)
	);
	CREATE TABLE IF NOT EXISTS player_rounds (
		matchid   INTEGER NOT NULL,
		round     INTEGER NOT NULL,
		steamid64 INTEGER NOT NULL,
		side      INTEGER NOT NULL,
		kills     INTEGER NOT NULL,
		assists   INTEGER NOT NULL,
		damage    INTEGER NOT NULL,
		died      INTEGER NOT NULL,
		traded    INTEGER NOT NULL,
		kast      INTEGER NOT NULL,
		opening   INTEGER NOT NULL,
		clutch    INTEGER NOT NULL,
		clutch_won INTEGER NOT NULL,
		PRIMARY KEY (matchid, round, steamid64)
	);
	-- weapon 0 is the player's whole match; any other is an item definition index and carries only
	-- the per-gun columns, the rest staying 0.
	CREATE TABLE IF NOT EXISTS player_stats (
		matchid   INTEGER NOT NULL,
		steamid64 INTEGER NOT NULL,
		weapon    INTEGER NOT NULL,
		name      TEXT    NOT NULL,
		rounds    INTEGER NOT NULL DEFAULT 0` + columnDDL(playerColumns) + `,
		PRIMARY KEY (matchid, steamid64, weapon)
	);
	CREATE INDEX IF NOT EXISTS player_stats_player ON player_stats (steamid64, weapon);
	CREATE TABLE IF NOT EXISTS weapons (
		def   INTEGER PRIMARY KEY,
		name  TEXT NOT NULL,
		floor REAL -- lowest standing inaccuracy seen; see demostats/shots.go
	);`
}

// OpenWrite opens (creating if need be) the database for the parser.
func OpenWrite(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema()); err != nil {
		db.Close()
		return nil, fmt.Errorf("schema: %w", err)
	}
	return db, nil
}

// OpenRead opens it read-only for the site. The parser keeps it in rollback-journal mode, so a
// reader needs no write access beside it.
func OpenRead(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?mode=ro&_pragma=busy_timeout(2000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	return db, nil
}

// Demo is one row of demos.
type Demo struct {
	File     string
	Size     int64
	MatchID  int64 // 0 if unmatched
	Status   string
	Note     string
	Version  int
	ParsedAt string
	Map      string
	Rounds   int
}

// Demos is every demo the parser has seen, by file name.
func Demos(db *sql.DB) (map[string]Demo, error) {
	rows, err := db.Query(`SELECT file, size, COALESCE(matchid, 0), status, note, version, parsed_at, map, rounds FROM demos`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Demo{}
	for rows.Next() {
		var d Demo
		if err := rows.Scan(&d.File, &d.Size, &d.MatchID, &d.Status, &d.Note, &d.Version, &d.ParsedAt, &d.Map, &d.Rounds); err != nil {
			return nil, err
		}
		out[d.File] = d
	}
	return out, rows.Err()
}

// Floors is the stored per-weapon inaccuracy floors.
func Floors(db *sql.DB) (map[uint32]float64, error) {
	rows, err := db.Query(`SELECT def, floor FROM weapons WHERE floor IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uint32]float64{}
	for rows.Next() {
		var def uint32
		var f float64
		if err := rows.Scan(&def, &f); err != nil {
			return nil, err
		}
		out[def] = f
	}
	return out, rows.Err()
}

// RecordStatus writes a demo's row and nothing else: a demo that produced no stats.
func RecordStatus(db *sql.DB, d Demo) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if d.MatchID != 0 {
		if err := clearMatch(tx, d.MatchID); err != nil {
			return err
		}
	}
	if err := putDemo(tx, d); err != nil {
		return err
	}
	return tx.Commit()
}

func putDemo(tx *sql.Tx, d Demo) error {
	var match any
	if d.MatchID != 0 {
		match = d.MatchID
	}
	if d.ParsedAt == "" {
		d.ParsedAt = time.Now().UTC().Format("2006-01-02T15:04:05")
	}
	_, err := tx.Exec(`INSERT OR REPLACE INTO demos (file, size, matchid, status, note, version, parsed_at, map, rounds)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, d.File, d.Size, match, d.Status, d.Note, Version, d.ParsedAt, d.Map, d.Rounds)
	return err
}

func clearMatch(tx *sql.Tx, matchID int64) error {
	for _, table := range []string{"rounds", "player_rounds", "player_stats"} {
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE matchid = ?`, matchID); err != nil {
			return err
		}
	}
	return nil
}

// Store replaces one match's stats with a parse result, in one transaction.
func Store(db *sql.DB, d Demo, r *demostats.Result) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := clearMatch(tx, d.MatchID); err != nil {
		return err
	}
	d.Status, d.Map, d.Rounds = StatusOK, r.Map, len(r.Rounds)
	if err := putDemo(tx, d); err != nil {
		return err
	}
	for _, rr := range r.Rounds {
		if _, err := tx.Exec(`INSERT INTO rounds (matchid, round, winner, end_kind) VALUES (?, ?, ?, ?)`,
			d.MatchID, rr.Number, int(rr.Winner), int(rr.EndKind)); err != nil {
			return err
		}
	}
	for _, pr := range r.PlayerRounds {
		if _, err := tx.Exec(`INSERT INTO player_rounds (matchid, round, steamid64, side, kills, assists, damage,
			died, traded, kast, opening, clutch, clutch_won) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			d.MatchID, pr.Round, int64(pr.SteamID), int(pr.Side), pr.Kills, pr.Assists, pr.Damage, pr.Died,
			pr.Traded, pr.KAST, pr.Opening, pr.Clutch, pr.ClutchOK); err != nil {
			return err
		}
	}
	insert := func(cols []column, steam uint64, weapon uint32, name string, rounds int, v reflect.Value) error {
		names := []string{"matchid", "steamid64", "weapon", "name", "rounds"}
		args := []any{d.MatchID, int64(steam), weapon, name, rounds}
		for _, c := range cols {
			names = append(names, c.name)
			args = append(args, c.value(v))
		}
		_, err := tx.Exec(`INSERT INTO player_stats (`+strings.Join(names, ", ")+`) VALUES (?`+
			strings.Repeat(", ?", len(names)-1)+`)`, args...)
		return err
	}
	for _, p := range r.Players {
		if err := insert(playerColumns, p.SteamID, 0, p.Name, p.Rounds, reflect.ValueOf(*p)); err != nil {
			return err
		}
		for def, c := range p.Weapons {
			ps := demostats.PlayerStats{Counts: *c}
			if err := insert(countColumns, p.SteamID, def, p.Name, 0, reflect.ValueOf(ps)); err != nil {
				return err
			}
		}
	}
	for def, name := range r.WeaponNames {
		var floor any
		if f, ok := r.Floors[def]; ok {
			floor = f
		}
		if _, err := tx.Exec(`INSERT INTO weapons (def, name, floor) VALUES (?, ?, ?)
			ON CONFLICT (def) DO UPDATE SET name = excluded.name,
				floor = CASE WHEN weapons.floor IS NULL OR excluded.floor < weapons.floor
				             THEN COALESCE(excluded.floor, weapons.floor) ELSE weapons.floor END`,
			def, name, floor); err != nil {
			return err
		}
	}
	return tx.Commit()
}
