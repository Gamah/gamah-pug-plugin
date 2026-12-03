package statsdb

import (
	"database/sql"
	"reflect"
	"strings"

	"github.com/Gamah/gamah-pug-plugin/web/internal/demostats"
)

// Line is a set of player_stats rows added together: one player's match, a player's career, or one
// gun's share of either. Key is whatever the rows were grouped by.
type Line struct {
	Key     int64
	SteamID uint64
	Weapon  uint32
	Name    string
	Matches int
	demostats.PlayerStats
}

// sum adds player_stats rows together, grouped by groupBy (an expression over the table).
func sum(db *sql.DB, groupBy, where string, args ...any) ([]Line, error) {
	sel := []string{groupBy, "MAX(steamid64)", "MAX(weapon)",
		"MAX(name)",
		"COUNT(DISTINCT matchid)", "SUM(rounds)"}
	for _, c := range playerColumns {
		sel = append(sel, "SUM("+c.name+")")
	}
	rows, err := db.Query(`SELECT `+strings.Join(sel, ", ")+` FROM player_stats s WHERE `+where+
		` GROUP BY `+groupBy, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Line
	for rows.Next() {
		var l Line
		var steam, weapon int64
		vals := make([]float64, len(playerColumns))
		dest := []any{&l.Key, &steam, &weapon, &l.Name, &l.Matches, &l.Rounds}
		for i := range vals {
			dest = append(dest, &vals[i])
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		l.SteamID, l.Weapon = uint64(steam), uint32(weapon)
		l.PlayerStats.SteamID, l.PlayerStats.Name = l.SteamID, l.Name
		v := reflect.ValueOf(&l.PlayerStats).Elem()
		for i, c := range playerColumns {
			c.set(v, vals[i])
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// MatchPlayers is each player's whole-match line, keyed by SteamID.
func MatchPlayers(db *sql.DB, matchID int64) (map[uint64]Line, error) {
	ls, err := sum(db, "steamid64", "matchid = ? AND weapon = 0", matchID)
	return bySteam(ls), err
}

// MatchWeapons is one player's per-gun lines in one match.
func MatchWeapons(db *sql.DB, matchID int64, steamID uint64) ([]Line, error) {
	return sum(db, "weapon", "matchid = ? AND steamid64 = ? AND weapon <> 0", matchID, int64(steamID))
}

// Career is a player's lines over every parsed match, or nil if none were parsed.
func Career(db *sql.DB, steamID uint64) (*Line, error) {
	ls, err := sum(db, "steamid64", "steamid64 = ? AND weapon = 0", int64(steamID))
	if err != nil || len(ls) == 0 {
		return nil, err
	}
	return &ls[0], nil
}

// CareerWeapons is a player's per-gun lines over every parsed match.
func CareerWeapons(db *sql.DB, steamID uint64) ([]Line, error) {
	return sum(db, "weapon", "steamid64 = ? AND weapon <> 0", int64(steamID))
}

// CareerMatches is a player's whole-match line per parsed match, keyed by match id.
func CareerMatches(db *sql.DB, steamID uint64) (map[int64]Line, error) {
	ls, err := sum(db, "matchid", "steamid64 = ? AND weapon = 0", int64(steamID))
	out := map[int64]Line{}
	for _, l := range ls {
		out[l.Key] = l
	}
	return out, err
}

// Everyone is every player's career line, keyed by SteamID.
func Everyone(db *sql.DB) (map[uint64]Line, error) {
	ls, err := sum(db, "steamid64", "weapon = 0")
	return bySteam(ls), err
}

func bySteam(ls []Line) map[uint64]Line {
	out := map[uint64]Line{}
	for _, l := range ls {
		out[l.SteamID] = l
	}
	return out
}

// RoundRow is one live round.
type RoundRow struct {
	Number  int
	Winner  demostats.Side
	EndKind demostats.EndKind
}

// Rounds is a match's live rounds in order.
func Rounds(db *sql.DB, matchID int64) ([]RoundRow, error) {
	rows, err := db.Query(`SELECT round, winner, end_kind FROM rounds WHERE matchid = ? ORDER BY round`, matchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RoundRow
	for rows.Next() {
		var r RoundRow
		if err := rows.Scan(&r.Number, &r.Winner, &r.EndKind); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// PlayerRounds is every player's line in every round of a match.
func PlayerRounds(db *sql.DB, matchID int64) ([]demostats.PlayerRound, error) {
	rows, err := db.Query(`SELECT round, steamid64, side, kills, assists, damage, died, traded, kast, opening,
		clutch, clutch_won FROM player_rounds WHERE matchid = ? ORDER BY round, steamid64`, matchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []demostats.PlayerRound
	for rows.Next() {
		var p demostats.PlayerRound
		var steam int64
		if err := rows.Scan(&p.Round, &steam, &p.Side, &p.Kills, &p.Assists, &p.Damage, &p.Died, &p.Traded,
			&p.KAST, &p.Opening, &p.Clutch, &p.ClutchOK); err != nil {
			return nil, err
		}
		p.SteamID = uint64(steam)
		out = append(out, p)
	}
	return out, rows.Err()
}

// DemoForMatch is the parse status of a match's demo, or nil if none was parsed.
func DemoForMatch(db *sql.DB, matchID int64) (*Demo, error) {
	var d Demo
	err := db.QueryRow(`SELECT file, size, COALESCE(matchid, 0), status, note, version, parsed_at, map, rounds
		FROM demos WHERE matchid = ? ORDER BY parsed_at DESC LIMIT 1`, matchID).
		Scan(&d.File, &d.Size, &d.MatchID, &d.Status, &d.Note, &d.Version, &d.ParsedAt, &d.Map, &d.Rounds)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &d, err
}

// WeaponNames is the display name of every gun seen.
func WeaponNames(db *sql.DB) (map[uint32]string, error) {
	rows, err := db.Query(`SELECT def, name FROM weapons`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uint32]string{}
	for rows.Next() {
		var def uint32
		var name string
		if err := rows.Scan(&def, &name); err != nil {
			return nil, err
		}
		out[def] = name
	}
	return out, rows.Err()
}
