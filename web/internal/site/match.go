package site

import (
	"database/sql"
	"fmt"
	"net/http"
	"sort"
	"strconv"

	"github.com/Gamah/gamah-pug-plugin/web/internal/demostats"
	"github.com/Gamah/gamah-pug-plugin/web/internal/gppdb"
	"github.com/Gamah/gamah-pug-plugin/web/internal/statsdb"
)

const pageSize = 25

func (s *Server) matches(w http.ResponseWriter, r *http.Request) {
	pg, _ := strconv.Atoi(r.URL.Query().Get("page"))
	pg = max(pg, 0)
	db, err := s.openGPP()
	if err != nil {
		s.fail(w, err)
		return
	}
	defer db.Close()
	// One more than a page, so "older" appears only when there is an older page.
	ms, err := gppdb.RecentMatches(db, pageSize+1, pg*pageSize, s.testRuns(db))
	if err != nil {
		s.fail(w, err)
		return
	}
	parsed := map[int64]string{}
	if sdb, _ := s.openStats(); sdb != nil {
		if ds, err := statsdb.Demos(sdb); err == nil {
			for _, d := range ds {
				if d.MatchID != 0 {
					parsed[d.MatchID] = statusText[d.Status]
				}
			}
		}
		sdb.Close()
	}
	type row struct {
		ID                      int64
		When, Map, Team1, Team2 string
		Score1, Score2, Players int
		Finished                bool
		Stats                   string
	}
	body := struct {
		Rows         []row
		Newer, Older int
	}{Newer: pg - 1}
	if len(ms) > pageSize {
		ms, body.Older = ms[:pageSize], pg+1
	}
	for _, m := range ms {
		body.Rows = append(body.Rows, row{ID: m.ID, When: stamp(m.StartedAt), Map: m.Map,
			Team1: gppdb.TeamLabel(m.Team1), Team2: gppdb.TeamLabel(m.Team2), Score1: m.Score1, Score2: m.Score2,
			Players: m.Players, Finished: m.Finished(), Stats: parsed[m.ID]})
	}
	s.render(w, http.StatusOK, "matches", page{Title: "Matches", Nav: "matches", Body: body})
}

// matchData is everything a match page draws from: the plugin's view and, if the demo was parsed,
// the parser's.
type matchData struct {
	m      *gppdb.Match
	scores []gppdb.Score
	demo   *statsdb.Demo
	lines  map[uint64]statsdb.Line
	rounds []statsdb.RoundRow
	prs    []demostats.PlayerRound
	sdb    *sql.DB
	teams  []string // team names in display order, the plugin's two first
	team   map[uint64]string
	start  map[string]demostats.Side // the side each team started on
}

func (s *Server) loadMatch(w http.ResponseWriter, r *http.Request) (*matchData, func()) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.notFound(w, "No such match.")
		return nil, nil
	}
	db, err := s.openGPP()
	if err != nil {
		s.fail(w, err)
		return nil, nil
	}
	d := &matchData{team: map[uint64]string{}, start: map[string]demostats.Side{}}
	closeAll := func() {
		db.Close()
		if d.sdb != nil {
			d.sdb.Close()
		}
	}
	if d.m, err = gppdb.GetMatch(db, id); err != nil || d.m == nil {
		closeAll()
		if err != nil {
			s.fail(w, err)
		} else {
			s.notFound(w, fmt.Sprintf("No match %d.", id))
		}
		return nil, nil
	}
	if d.scores, err = gppdb.Scoreboard(db, id); err != nil {
		closeAll()
		s.fail(w, err)
		return nil, nil
	}
	seen := map[string]bool{}
	for _, t := range append([]string{d.m.Team1, d.m.Team2}, teamsOf(d.scores)...) {
		if !seen[t] {
			seen[t] = true
			d.teams = append(d.teams, t)
		}
	}
	for _, sc := range d.scores {
		d.team[sc.SteamID] = sc.Team
	}
	if d.sdb, _ = s.openStats(); d.sdb != nil {
		d.demo, _ = statsdb.DemoForMatch(d.sdb, id)
		if d.demo != nil && d.demo.Status == statsdb.StatusOK {
			d.lines, _ = statsdb.MatchPlayers(d.sdb, id)
			d.rounds, _ = statsdb.Rounds(d.sdb, id)
			d.prs, _ = statsdb.PlayerRounds(d.sdb, id)
		}
	}
	for _, pr := range d.prs {
		if t := d.team[pr.SteamID]; pr.Round == 1 && t != "" && d.start[t] == demostats.SideNone {
			d.start[t] = pr.Side
		}
	}
	return d, closeAll
}

func teamsOf(scores []gppdb.Score) []string {
	var out []string
	for _, s := range scores {
		out = append(out, s.Team)
	}
	return out
}

// notice says why a match has no demo stats, when it has none.
func (d *matchData) notice(statsConfigured bool) string {
	switch {
	case d.lines != nil:
		return ""
	case !statsConfigured:
		return ""
	case d.demo == nil && !d.m.Finished():
		return "This match has no result, so there is no demo to read."
	case d.demo == nil:
		return "This match's demo has not been read yet, so only the server's own counts are shown."
	case d.demo.Status == statsdb.StatusBots:
		return "Bots played in this match, so it was a test run and its demo stats are not counted."
	case d.demo.Status == statsdb.StatusMismatch:
		return "The demo for this match did not agree with the recorded score (" + d.demo.Note + "), so its stats are not shown."
	}
	return "This match's demo could not be read: " + statusText[d.demo.Status] + "."
}

func (d *matchData) head() *scoreHead {
	m := d.m
	h := &scoreHead{Team1: gppdb.TeamLabel(m.Team1), Team2: gppdb.TeamLabel(m.Team2), Score1: m.Score1, Score2: m.Score2,
		Win1: m.Winner != "" && m.Winner == m.Team1, Win2: m.Winner != "" && m.Winner == m.Team2,
		Class1: sideClass(d.start[m.Team1]), Class2: sideClass(d.start[m.Team2])}
	if s := d.start[m.Team1]; s != demostats.SideNone {
		h.Note1 = "started " + sideName(s)
	}
	if s := d.start[m.Team2]; s != demostats.SideNone {
		h.Note2 = "started " + sideName(s)
	}
	return h
}

func (d *matchData) meta() []link {
	m := d.m
	out := []link{{Text: fmt.Sprintf("Match %d", m.ID)}}
	if m.Winner != "" {
		out = append(out, link{Text: gppdb.TeamLabel(m.Winner) + " won"})
	} else if !m.Finished() {
		out = append(out, link{Text: "no result recorded"})
	}
	if d.demo != nil {
		out = append(out, link{Text: d.demo.File, Href: "/demos/" + d.demo.File})
	} else if m.Demo != "" {
		out = append(out, link{Text: m.Demo, Href: "/demos/" + m.Demo})
	}
	return out
}

// groups lays the match's players out by team, with rows made by row.
func (d *matchData) groups(row func(steam uint64, name string) (Row, bool)) []Group {
	var out []Group
	placed := map[uint64]bool{}
	for _, t := range d.teams {
		g := Group{Head: gppdb.TeamLabel(t), Class: sideClass(d.start[t])}
		if s := d.start[t]; s != demostats.SideNone {
			g.Tag = sideName(s) + " first"
		}
		if t == d.m.Team1 {
			g.Score = strconv.Itoa(d.m.Score1)
		} else if t == d.m.Team2 {
			g.Score = strconv.Itoa(d.m.Score2)
		}
		if t == "" {
			g.Head = "No team"
		}
		for _, sc := range d.scores {
			if sc.Team != t {
				continue
			}
			if r, ok := row(sc.SteamID, sc.Name); ok {
				g.Rows = append(g.Rows, r)
				placed[sc.SteamID] = true
			}
		}
		if len(g.Rows) > 0 {
			out = append(out, g)
		}
	}
	// Anyone the demo saw play whom the plugin did not count.
	var rest Group
	rest.Head = "Not on the scoreboard"
	for steam, l := range d.lines {
		if placed[steam] {
			continue
		}
		if r, ok := row(steam, l.Name); ok {
			rest.Rows = append(rest.Rows, r)
		}
	}
	sort.Slice(rest.Rows, func(i, j int) bool { return rest.Rows[i].Label < rest.Rows[j].Label })
	if len(rest.Rows) > 0 {
		out = append(out, rest)
	}
	return out
}

func (s *Server) match(w http.ResponseWriter, r *http.Request) {
	d, done := s.loadMatch(w, r)
	if d == nil {
		return
	}
	defer done()
	q := r.URL.Query()
	tab := q.Get("tab")
	sortKey := q.Get("sort")
	m := d.m

	p := &statsPage{Kicker: fmt.Sprintf("%s · %s", m.Map, stamp(m.StartedAt)), Score: d.head(), Meta: d.meta(),
		Notice: d.notice(s.Stats != "")}
	if d.lines != nil {
		p.Kicker += fmt.Sprintf(" · %d rounds", len(d.rounds))
		p.Tabs = tabs(tab, q, [2]string{"", "Overview"}, [2]string{"aim", "Aim"}, [2]string{"duels", "Duels & utility"},
			[2]string{"guns", "Guns"}, [2]string{"rounds", "Rounds"})
	}
	href := func(steam uint64) string { return fmt.Sprintf("/match/%d/player/%d", m.ID, steam) }
	demoRow := func(steam uint64, name string) (Row, bool) {
		l, ok := d.lines[steam]
		if !ok {
			return Row{}, false
		}
		ps := l.PlayerStats
		return Row{Label: name, Href: href(steam), Stats: &ps}, true
	}
	table := func(c []Col) *TableView {
		tv := buildTable("scoreboard", "Player", c, d.groups(demoRow), sortKey, q)
		return &tv
	}

	switch {
	case d.lines == nil:
		// The plugin's own counts, which is all there is without a parsed demo.
		byID := map[uint64]gppdb.Score{}
		for _, sc := range d.scores {
			byID[sc.SteamID] = sc
		}
		tv := buildTable("scoreboard", "Player", pick("k", "d", "a", "kd", "dmg", "hs"), d.groups(func(steam uint64, name string) (Row, bool) {
			sc := byID[steam]
			return Row{Label: name, Href: fmt.Sprintf("/player/%d", steam),
				Stats: statsOf(sc.Kills, sc.Deaths, sc.Assists, sc.Damage, sc.Headshots)}, true
		}), sortKey, q)
		p.Sections = []section{{Heading: "Scoreboard", Table: &tv}}
	case tab == "aim":
		p.Sections = []section{{Heading: "Aim", Table: table(aimCols)}}
		p.Legend = aimCols
	case tab == "duels":
		p.Sections = []section{{Heading: "Duels & utility", Table: table(duelCols)}}
		p.Legend = duelCols
	case tab == "guns":
		p.Sections = s.matchGuns(d, sortKey, q)
		p.Legend = gunCols
	case tab == "rounds":
		p.Timeline = timeline(d.rounds)
		p.Grid = d.grid()
	default:
		p.Sections = []section{{Heading: "Scoreboard", Table: table(overviewCols)}}
		p.Timeline = timeline(d.rounds)
	}
	title := fmt.Sprintf("%s %d : %d %s on %s", gppdb.TeamLabel(m.Team1), m.Score1, m.Score2, gppdb.TeamLabel(m.Team2), m.Map)
	s.render(w, http.StatusOK, "stats", page{Title: title, Nav: "matches", Body: p})
}

// matchGuns is one table per gun, every player who used it a row, the most lethal gun first.
func (s *Server) matchGuns(d *matchData, sortKey string, q map[string][]string) []section {
	names, _ := statsdb.WeaponNames(d.sdb)
	type gun struct {
		def   uint32
		kills int
		rows  []Row
	}
	guns := map[uint32]*gun{}
	for _, sc := range d.scores {
		ws, err := statsdb.MatchWeapons(d.sdb, d.m.ID, sc.SteamID)
		if err != nil {
			continue
		}
		for _, wl := range ws {
			g := guns[wl.Weapon]
			if g == nil {
				g = &gun{def: wl.Weapon}
				guns[wl.Weapon] = g
			}
			ps := wl.PlayerStats
			g.kills += ps.Kills
			g.rows = append(g.rows, Row{Label: sc.Name, Href: fmt.Sprintf("/match/%d/player/%d", d.m.ID, sc.SteamID),
				Class: teamClass(d, sc.Team), Stats: &ps})
		}
	}
	list := make([]*gun, 0, len(guns))
	for _, g := range guns {
		if len(g.rows) > 0 && g.def != 0 {
			list = append(list, g)
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].kills > list[j].kills })
	var out []section
	for _, g := range list {
		sort.Slice(g.rows, func(i, j int) bool { return g.rows[i].Stats.Kills > g.rows[j].Stats.Kills })
		tv := buildTable("", "Player", gunCols, []Group{{Rows: g.rows}}, sortKey, q)
		out = append(out, section{Heading: gunName(names, g.def), Table: &tv})
	}
	return out
}

func teamClass(d *matchData, team string) string { return sideClass(d.start[team]) }

func gunName(names map[uint32]string, def uint32) string {
	if n := names[def]; n != "" {
		return n
	}
	return fmt.Sprintf("weapon %d", def)
}

// grid is each player's kills per round.
func (d *matchData) grid() *grid {
	won := map[int]demostats.Side{}
	g := &grid{Span: len(d.rounds) + 1}
	for _, r := range d.rounds {
		g.Rounds = append(g.Rounds, r.Number)
		won[r.Number] = r.Winner
	}
	by := map[uint64]map[int]demostats.PlayerRound{}
	for _, pr := range d.prs {
		if by[pr.SteamID] == nil {
			by[pr.SteamID] = map[int]demostats.PlayerRound{}
		}
		by[pr.SteamID][pr.Round] = pr
	}
	for _, grp := range d.groups(func(steam uint64, name string) (Row, bool) {
		_, ok := by[steam]
		return Row{Label: name, Href: fmt.Sprintf("/match/%d/player/%d", d.m.ID, steam), Stats: &demostats.PlayerStats{SteamID: steam}}, ok
	}) {
		gg := gridGroup{Head: grp.Head, Class: grp.Class}
		for _, row := range grp.Rows {
			gr := gridRow{Label: row.Label, Href: row.Href}
			for _, n := range g.Rounds {
				pr, ok := by[row.Stats.SteamID][n]
				if !ok {
					gr.Cells = append(gr.Cells, gridCell{Text: "", Class: "num zero"})
					continue
				}
				c := gridCell{Text: strconv.Itoa(pr.Kills), Class: "num " + sideClass(pr.Side)}
				if pr.Kills == 0 {
					c.Text, c.Class = "", c.Class+" zero"
				}
				if pr.Died {
					c.Text += "†"
					if pr.Traded {
						c.Text += "°"
					}
				}
				if pr.ClutchOK {
					c.Text += "*"
				}
				if pr.Kills >= 3 || pr.ClutchOK {
					c.Class += " best"
				}
				c.Title = fmt.Sprintf("Round %d, %s: %d kills, %d damage", n, sideName(pr.Side), pr.Kills, pr.Damage)
				if won[n] == pr.Side {
					c.Title += ", round won"
				}
				gr.Cells = append(gr.Cells, c)
			}
			gg.Rows = append(gg.Rows, gr)
		}
		g.Groups = append(g.Groups, gg)
	}
	return g
}

func (s *Server) matchPlayer(w http.ResponseWriter, r *http.Request) {
	steam, ok := parseSteam(r.PathValue("steam"))
	if !ok {
		s.notFound(w, "That is not a SteamID64.")
		return
	}
	d, done := s.loadMatch(w, r)
	if d == nil {
		return
	}
	defer done()
	l, ok := d.lines[steam]
	if !ok {
		http.Redirect(w, r, fmt.Sprintf("/player/%d", steam), http.StatusFound)
		return
	}
	m := d.m
	q := r.URL.Query()
	ps := l.PlayerStats
	team := d.team[steam]
	p := &statsPage{Kicker: fmt.Sprintf("%s · %s · %s %d : %d %s", m.Map, stamp(m.StartedAt),
		gppdb.TeamLabel(m.Team1), m.Score1, m.Score2, gppdb.TeamLabel(m.Team2)), Heading: l.Name,
		Meta: []link{{Text: fmt.Sprint(steam), Href: fmt.Sprintf("/player/%d", steam), Class: "steamid"},
			{Text: "back to the match", Href: fmt.Sprintf("/match/%d", m.ID)}},
		Tiles: tilesFor(&ps)}
	if team != "" {
		p.Meta = append(p.Meta, link{Text: "played for " + gppdb.TeamLabel(team)})
	}
	one := []Group{{Rows: []Row{{Label: "This match", Stats: &ps}}}}
	aim := buildTable("", "", aimCols, one, "", nil)
	duels := buildTable("", "", duelCols, one, "", nil)
	names, _ := statsdb.WeaponNames(d.sdb)
	ws, _ := statsdb.MatchWeapons(d.sdb, m.ID, steam)
	var gunRows []Row
	for _, wl := range ws {
		wps := wl.PlayerStats
		gunRows = append(gunRows, Row{Label: gunName(names, wl.Weapon), Stats: &wps})
	}
	sort.Slice(gunRows, func(i, j int) bool { return gunRows[i].Stats.Kills > gunRows[j].Stats.Kills })
	guns := buildTable("", "Gun", gunCols, []Group{{Rows: gunRows}}, q.Get("sort"), q)
	p.Sections = []section{{Heading: "Aim", Table: &aim}, {Heading: "Duels & utility", Table: &duels},
		{Heading: "Guns", Table: &guns}}

	won := map[int]demostats.Side{}
	for _, r := range d.rounds {
		won[r.Number] = r.Winner
	}
	p.LinesHeading = "Round by round"
	p.LinesHead = []lineHead{{Label: "Round"}, {Label: "Side"}, {Label: "Result"}, {Label: "K", Num: true},
		{Label: "A", Num: true}, {Label: "Damage", Num: true}, {Label: "Died"}, {Label: "KAST"}, {Label: "Opening"}, {Label: "Clutch"}}
	for _, pr := range d.prs {
		if pr.SteamID != steam {
			continue
		}
		res, resClass := "lost", "loss"
		if won[pr.Round] == pr.Side {
			res, resClass = "won", "win"
		}
		died := ""
		if pr.Died {
			died = "died"
			if pr.Traded {
				died = "died, traded"
			}
		}
		kast := ""
		if pr.KAST {
			kast = "yes"
		}
		opening := map[int]string{1: "opening kill", -1: "opening death"}[pr.Opening]
		clutch := ""
		if pr.Clutch > 0 {
			clutch = fmt.Sprintf("1v%d", pr.Clutch)
			if pr.ClutchOK {
				clutch += " won"
			}
		}
		p.Lines = append(p.Lines, lineRow{Class: sideClass(pr.Side), Cells: []lineCell{
			{Text: strconv.Itoa(pr.Round), Class: "num"}, {Text: sideName(pr.Side)}, {Text: res, Result: resClass},
			{Text: strconv.Itoa(pr.Kills), Class: "num"}, {Text: strconv.Itoa(pr.Assists), Class: "num"},
			{Text: strconv.Itoa(pr.Damage), Class: "num"}, {Text: died, Class: "dim"}, {Text: kast, Class: "dim"},
			{Text: opening, Class: "dim"}, {Text: clutch, Class: "dim"}}})
	}
	p.Legend = append(append([]Col{}, aimCols...), duelCols...)
	s.render(w, http.StatusOK, "stats", page{Title: l.Name + " in match " + strconv.FormatInt(m.ID, 10), Nav: "matches", Body: p})
}
