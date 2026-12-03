package site

import (
	"fmt"
	"html/template"
	"math"
	"net/url"
	"sort"

	"github.com/Gamah/gamah-pug-plugin/web/internal/demostats"
)

// Row is one line of a stat table: a label (usually a player) and their stats.
type Row struct {
	Label string
	Href  string
	Class string // "ct" or "t" for a team colour, "" otherwise
	Stats *demostats.PlayerStats
}

// Group is a run of rows under a heading, a team in a scoreboard. An empty Head draws no heading.
type Group struct {
	Head, Class, Tag, Score string
	Rows                    []Row
}

type headView struct {
	Label, Title, Href, Sort string
}

type cellView struct {
	Text, Class string
	Meter       template.CSS // the bar's fill, a number the code wrote
}

type rowView struct {
	Label, Href, Class string
	Cells              []cellView
}

type groupView struct {
	Head, Class, Tag, Score string
	Rows                    []rowView
}

// TableView is what the table template draws.
type TableView struct {
	Class     string
	LabelHead string
	Head      []headView
	Groups    []groupView
	Span      int
}

// buildTable lays out groups of rows under cols. sortKey, if it names a column, orders each group by
// it (best first); base is the page's query, to which a header link adds its sort key.
func buildTable(class, labelHead string, cols []Col, groups []Group, sortKey string, base url.Values) TableView {
	tv := TableView{Class: class, LabelHead: labelHead, Span: len(cols) + 1}
	sortCol := -1
	for i, c := range cols {
		h := headView{Label: c.Label, Title: c.Title}
		if base != nil && c.Better != 0 {
			q := url.Values{}
			for k, v := range base {
				q[k] = v
			}
			q.Set("sort", c.Key)
			h.Href = "?" + q.Encode()
		}
		if c.Key == sortKey {
			sortCol = i
			h.Sort = "descending"
			if c.Better < 0 {
				h.Sort = "ascending"
			}
		}
		tv.Head = append(tv.Head, h)
	}

	// The best value in each column, over every row in the table, when at least two rows have one.
	best := make([]float64, len(cols))
	for i, c := range cols {
		best[i] = math.NaN()
		if c.Better == 0 {
			continue
		}
		n := 0
		for _, g := range groups {
			for _, r := range g.Rows {
				v, ok := c.Val(r.Stats)
				if !ok {
					continue
				}
				n++
				if math.IsNaN(best[i]) || float64(c.Better)*(v-best[i]) > 0 {
					best[i] = v
				}
			}
		}
		if n < 2 {
			best[i] = math.NaN()
		}
	}

	for _, g := range groups {
		rows := g.Rows
		if sortCol >= 0 {
			c := cols[sortCol]
			rows = append([]Row(nil), rows...)
			sort.SliceStable(rows, func(a, b int) bool {
				va, oka := c.Val(rows[a].Stats)
				vb, okb := c.Val(rows[b].Stats)
				if oka != okb {
					return oka
				}
				if c.Better < 0 {
					return va < vb
				}
				return va > vb
			})
		}
		gv := groupView{Head: g.Head, Class: g.Class, Tag: g.Tag, Score: g.Score}
		for _, r := range rows {
			rv := rowView{Label: r.Label, Href: r.Href, Class: r.Class}
			for i, c := range cols {
				v, ok := c.Val(r.Stats)
				cell := cellView{Text: "–", Class: "num zero"}
				if ok {
					cell = cellView{Text: format(v, c.Prec), Class: "num"}
					if v == best[i] {
						cell.Class = "num best"
					}
					if c.Meter {
						cell.Meter = template.CSS(fmt.Sprintf("--v:%.0f%%", math.Max(0, math.Min(100, v))))
					}
				}
				rv.Cells = append(rv.Cells, cell)
			}
			gv.Rows = append(gv.Rows, rv)
		}
		tv.Groups = append(tv.Groups, gv)
	}
	return tv
}

func format(v float64, prec int) string {
	return fmt.Sprintf("%.*f", prec, v)
}
