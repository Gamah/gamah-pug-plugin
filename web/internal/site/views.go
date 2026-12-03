package site

import (
	"fmt"
	"net/url"

	"github.com/Gamah/gamah-pug-plugin/web/internal/demostats"
	"github.com/Gamah/gamah-pug-plugin/web/internal/statsdb"
)

// The view model the stats template draws: a match, a player in a match, or a player's profile.
type statsPage struct {
	Kicker, Heading string
	Score           *scoreHead
	Meta            []link
	Tiles           []tile
	Tabs            []tab
	Notice          string
	Sections        []section
	Timeline        []roundView
	Grid            *grid
	LinesHeading    string
	LinesHead       []lineHead
	Lines           []lineRow
	Legend          []Col
	Links           []link
}

type link struct{ Text, Href, Class string }

type tab struct {
	Label, Href string
	Active      bool
}

type tile struct{ Label, Value, Sub string }

type section struct {
	Heading, Text string
	Table         *TableView
}

type scoreHead struct {
	Team1, Team2, Note1, Note2, Class1, Class2 string
	Score1, Score2                             int
	Win1, Win2                                 bool
}

type roundView struct {
	Number            int
	Class, End, Title string
	Half              bool
}

type grid struct {
	Rounds []int
	Span   int
	Groups []gridGroup
}

type gridGroup struct {
	Head, Class string
	Rows        []gridRow
}

type gridRow struct {
	Label, Href string
	Cells       []gridCell
}

type gridCell struct{ Text, Class, Title string }

type lineHead struct {
	Label, Title string
	Num          bool
}

type lineRow struct {
	Class string
	Cells []lineCell
}

type lineCell struct{ Text, Class, Href, Result string }

func tabs(active string, base url.Values, names ...[2]string) []tab {
	var out []tab
	for _, n := range names {
		q := url.Values{}
		for k, v := range base {
			if k != "sort" {
				q[k] = v
			}
		}
		q.Set("tab", n[0])
		out = append(out, tab{Label: n[1], Href: "?" + q.Encode(), Active: n[0] == active})
	}
	return out
}

func sideClass(s demostats.Side) string {
	switch s {
	case demostats.SideCT:
		return "ct"
	case demostats.SideT:
		return "t"
	}
	return ""
}

func sideName(s demostats.Side) string {
	switch s {
	case demostats.SideCT:
		return "CT"
	case demostats.SideT:
		return "T"
	}
	return ""
}

var endNames = map[demostats.EndKind][2]string{
	demostats.EndElimination: {"elim", "elimination"},
	demostats.EndBomb:        {"bomb", "bomb exploded"},
	demostats.EndDefuse:      {"defuse", "bomb defused"},
	demostats.EndTime:        {"time", "time ran out"},
}

// halfBefore marks where the sides swap: after 12 of GPP's 24 regulation rounds (mp_maxrounds), then
// every 3 rounds of overtime (mp_overtime_maxrounds 6).
func halfBefore(n int) bool { return n == 13 || (n > 24 && (n-25)%3 == 0) }

func timeline(rounds []statsdb.RoundRow) []roundView {
	var out []roundView
	for _, r := range rounds {
		e := endNames[r.EndKind]
		title := fmt.Sprintf("Round %d: %s won", r.Number, sideName(r.Winner))
		if e[1] != "" {
			title += ", " + e[1]
		}
		out = append(out, roundView{Number: r.Number, Class: sideClass(r.Winner), End: e[0], Title: title,
			Half: halfBefore(r.Number)})
	}
	return out
}

func tilesFor(p *demostats.PlayerStats) []tile {
	val := func(key, unit string) string {
		c := cols[key]
		v, ok := c.Val(p)
		if !ok {
			return "–"
		}
		return format(v, c.Prec) + unit
	}
	return []tile{
		{Label: "K / D / A", Value: fmt.Sprintf("%d / %d / %d", p.Kills, p.Deaths, p.Assists), Sub: "K/D " + val("kd", "")},
		{Label: "ADR", Value: val("adr", ""), Sub: val("util", "") + " from utility"},
		{Label: "KAST", Value: val("kast", "%")},
		{Label: "HS", Value: val("hs", "%"), Sub: "accuracy " + val("acc", "%")},
		{Label: "Snap", Value: val("snap", " ms"), Sub: "TTD " + val("ttd", " ms")},
		{Label: "Counter-strafe", Value: val("cs", "%"), Sub: "spray " + val("spray", "°")},
	}
}

// statsOf turns the plugin's own counts into PlayerStats, for a match with no parsed demo.
func statsOf(k, d, a, dmg, hs int) *demostats.PlayerStats {
	p := &demostats.PlayerStats{Deaths: d, Assists: a}
	p.Kills, p.Damage, p.Headshots = k, dmg, hs
	return p
}
