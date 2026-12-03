package site

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"

	"github.com/Gamah/gamah-pug-plugin/web/internal/demostats"
	"github.com/Gamah/gamah-pug-plugin/web/internal/gppdb"
	"github.com/Gamah/gamah-pug-plugin/web/internal/statsdb"
)

func (s *Server) players(w http.ResponseWriter, r *http.Request) {
	db, err := s.openGPP()
	if err != nil {
		s.fail(w, err)
		return
	}
	defer db.Close()
	board, err := gppdb.Leaderboard(db, 500, s.testRuns(db))
	if err != nil {
		s.fail(w, err)
		return
	}
	career := map[uint64]statsdb.Line{}
	if sdb, _ := s.openStats(); sdb != nil {
		career, _ = statsdb.Everyone(sdb)
		sdb.Close()
	}
	gpp := map[uint64]gppdb.Totals{}
	var rows []Row
	for _, t := range board {
		gpp[t.SteamID] = t
		ps := &demostats.PlayerStats{SteamID: t.SteamID}
		if l, ok := career[t.SteamID]; ok {
			*ps = l.PlayerStats
			ps.SteamID = t.SteamID
		}
		rows = append(rows, Row{Label: t.Name, Href: fmt.Sprintf("/player/%d", t.SteamID), Stats: ps})
	}
	// The plugin's own counts, which cover every match, demo or not.
	lead := []Col{
		{Key: "matches", Label: "Matches", Title: "Matches played", Better: 1, Val: func(p *demostats.PlayerStats) (float64, bool) {
			return float64(gpp[p.SteamID].Matches), true
		}},
		{Key: "won", Label: "Won", Title: "Share of matches won", Better: 1, Meter: true, Val: func(p *demostats.PlayerStats) (float64, bool) {
			t := gpp[p.SteamID]
			return pct(t.Wins, t.Matches)
		}},
		{Key: "gkd", Label: "K/D", Title: "Kills per death, every match", Prec: 2, Better: 1, Val: func(p *demostats.PlayerStats) (float64, bool) {
			t := gpp[p.SteamID]
			if t.Deaths == 0 {
				return float64(t.Kills), true
			}
			return ratio(float64(t.Kills), t.Deaths)
		}},
	}
	q := r.URL.Query()
	c := append(lead, pick("adr", "kast", "hs", "snap", "ttd", "xhair", "spray", "cs")...)
	tv := buildTable("", "Player", c, []Group{{Rows: rows}}, q.Get("sort"), q)
	p := &statsPage{Kicker: "Everyone who has played", Heading: "Players",
		Sections: []section{{Table: &tv, Text: "Matches, wins and K/D count every match. The rest come from the demos that have been read."}},
		Legend:   c[3:]}
	if len(rows) == 0 {
		p.Sections = nil
		p.Notice = "Nobody has played a match yet."
	}
	s.render(w, http.StatusOK, "stats", page{Title: "Players", Nav: "players", Body: p})
}

func (s *Server) player(w http.ResponseWriter, r *http.Request) {
	steam, ok := parseSteam(r.PathValue("steam"))
	if !ok {
		s.notFound(w, "That is not a SteamID64.")
		return
	}
	db, err := s.openGPP()
	if err != nil {
		s.fail(w, err)
		return
	}
	defer db.Close()
	skip := s.testRuns(db)
	tot, err := gppdb.PlayerTotals(db, steam, skip)
	if err != nil {
		s.fail(w, err)
		return
	}
	if tot == nil {
		s.notFound(w, fmt.Sprintf("Nobody with SteamID %d has played a match here.", steam))
		return
	}
	history, err := gppdb.PlayerMatches(db, steam, 500, skip)
	if err != nil {
		s.fail(w, err)
		return
	}

	var career *statsdb.Line
	var perMatch map[int64]statsdb.Line
	var weapons []statsdb.Line
	var names map[uint32]string
	if sdb, _ := s.openStats(); sdb != nil {
		career, _ = statsdb.Career(sdb, steam)
		perMatch, _ = statsdb.CareerMatches(sdb, steam)
		weapons, _ = statsdb.CareerWeapons(sdb, steam)
		names, _ = statsdb.WeaponNames(sdb)
		sdb.Close()
	}

	q := r.URL.Query()
	tab := q.Get("tab")
	sortKey := q.Get("sort")
	p := &statsPage{Kicker: "Player", Heading: tot.Name,
		Meta: []link{{Text: fmt.Sprint(steam), Href: fmt.Sprintf("https://steamcommunity.com/profiles/%d", steam), Class: "steamid"},
			{Text: fmt.Sprintf("%d matches, %d won", tot.Matches, tot.Wins)}}}
	winPct, _ := pct(tot.Wins, tot.Matches)
	kd := float64(tot.Kills)
	if tot.Deaths > 0 {
		kd /= float64(tot.Deaths)
	}
	p.Tiles = []tile{
		{Label: "Matches", Value: strconv.Itoa(tot.Matches), Sub: fmt.Sprintf("%d won · %.0f%%", tot.Wins, winPct)},
		{Label: "K / D", Value: fmt.Sprintf("%.2f", kd), Sub: fmt.Sprintf("%d / %d", tot.Kills, tot.Deaths)},
	}
	if career != nil {
		ps := career.PlayerStats
		p.Meta = append(p.Meta, link{Text: fmt.Sprintf("%d with demo stats", career.Matches)})
		for _, t := range tilesFor(&ps)[1:] {
			p.Tiles = append(p.Tiles, t)
		}
		p.Tabs = tabs(tab, q, [2]string{"", "Overview"}, [2]string{"aim", "Aim"}, [2]string{"guns", "Guns"},
			[2]string{"matches", "Matches"})
	} else if s.Stats != "" {
		p.Notice = "None of this player's matches have had their demo read yet."
	}

	gunRows := func() []Row {
		var rows []Row
		for _, wl := range weapons {
			ps := wl.PlayerStats
			rows = append(rows, Row{Label: gunName(names, wl.Weapon), Stats: &ps})
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].Stats.Kills > rows[j].Stats.Kills })
		return rows
	}
	limit := 10
	switch tab {
	case "aim":
		if career != nil {
			ps := career.PlayerStats
			all := buildTable("", "", aimCols, []Group{{Rows: []Row{{Label: "All matches", Stats: &ps}}}}, "", nil)
			byGun := buildTable("", "Gun", aimCols, []Group{{Rows: gunRows()}}, sortKey, q)
			p.Sections = []section{{Heading: "Aim", Table: &all}, {Heading: "By gun", Table: &byGun}}
			p.Legend = aimCols
		}
		limit = 0
	case "guns":
		tv := buildTable("", "Gun", gunCols, []Group{{Rows: gunRows()}}, sortKey, q)
		p.Sections = []section{{Heading: "Guns", Table: &tv}}
		p.Legend = gunCols
		limit = 0
	case "matches":
		limit = len(history)
	default:
		if career != nil {
			ps := career.PlayerStats
			duels := buildTable("", "", duelCols, []Group{{Rows: []Row{{Label: "All matches", Stats: &ps}}}}, "", nil)
			p.Sections = []section{{Heading: "Duels & utility", Table: &duels}}
		}
	}
	if limit > 0 {
		p.LinesHeading = "Recent matches"
		if tab == "matches" {
			p.LinesHeading = "Matches"
		}
		p.LinesHead, p.Lines = historyLines(history[:min(limit, len(history))], perMatch, steam)
	}
	s.render(w, http.StatusOK, "stats", page{Title: tot.Name, Nav: "players", Body: p})
}

func historyLines(history []gppdb.MatchLine, perMatch map[int64]statsdb.Line, steam uint64) ([]lineHead, []lineRow) {
	head := []lineHead{{Label: "When"}, {Label: "Map"}, {Label: "Match"}, {Label: "Score", Num: true}, {Label: "Result"},
		{Label: "K", Num: true}, {Label: "D", Num: true}, {Label: "A", Num: true},
		{Label: "ADR", Num: true, Title: cols["adr"].Title}, {Label: "KAST", Num: true, Title: cols["kast"].Title},
		{Label: "Snap", Num: true, Title: cols["snap"].Title}, {Label: "Counter-strafe", Num: true, Title: cols["cs"].Title}}
	var rows []lineRow
	for _, h := range history {
		m, sc := h.Match, h.Score
		href := fmt.Sprintf("/match/%d", m.ID)
		stat := func(key string) lineCell {
			l, ok := perMatch[m.ID]
			if !ok {
				return lineCell{Text: "–", Class: "num zero"}
			}
			ps := l.PlayerStats
			v, ok := cols[key].Val(&ps)
			if !ok {
				return lineCell{Text: "–", Class: "num zero"}
			}
			return lineCell{Text: format(v, cols[key].Prec), Class: "num"}
		}
		if _, ok := perMatch[m.ID]; ok {
			href = fmt.Sprintf("/match/%d/player/%d", m.ID, steam)
		}
		res := lineCell{Text: "–", Class: "dim"}
		switch {
		case m.Winner == "":
		case m.Winner == sc.Team:
			res = lineCell{Text: "won", Result: "win"}
		default:
			res = lineCell{Text: "lost", Result: "loss"}
		}
		score := "–"
		if m.Finished() {
			score = fmt.Sprintf("%d : %d", m.Score1, m.Score2)
		}
		rows = append(rows, lineRow{Cells: []lineCell{
			{Text: stamp(m.StartedAt), Class: "dim"}, {Text: m.Map},
			{Text: gppdb.TeamLabel(m.Team1) + " vs " + gppdb.TeamLabel(m.Team2), Href: href},
			{Text: score, Class: "num"}, res,
			{Text: strconv.Itoa(sc.Kills), Class: "num"}, {Text: strconv.Itoa(sc.Deaths), Class: "num"},
			{Text: strconv.Itoa(sc.Assists), Class: "num"}, stat("adr"), stat("kast"), stat("snap"), stat("cs")}})
	}
	return head, rows
}
