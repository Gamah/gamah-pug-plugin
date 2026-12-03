package statsdb

import (
	"reflect"
	"strings"
	"unicode"

	"github.com/Gamah/gamah-pug-plugin/web/internal/demostats"
)

// The player_stats columns are the numeric fields of demostats.Counts and PlayerStats, named in
// snake_case and found by reflection, so a stat added to the analysis is a stat stored without a
// second list to keep in step. Multi [6]int becomes multi2..multi5.

type column struct {
	name  string
	path  []int // reflect field index path from PlayerStats
	elem  int   // array element for Multi; -1 otherwise
	float bool
}

var (
	playerColumns []column // every stat column, for the weapon = 0 total row
	countColumns  []column // the Counts subset, which is all a per-weapon row holds
)

func init() {
	typ := reflect.TypeOf(demostats.PlayerStats{})
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		switch {
		case f.Name == "Counts":
			for j := 0; j < f.Type.NumField(); j++ {
				cf := f.Type.Field(j)
				c := column{name: snake(cf.Name), path: []int{i, j}, elem: -1, float: cf.Type.Kind() == reflect.Float64}
				playerColumns = append(playerColumns, c)
				countColumns = append(countColumns, c)
			}
		case f.Name == "Multi":
			for n := 2; n <= 5; n++ {
				playerColumns = append(playerColumns, column{name: "multi" + string(rune('0'+n)), path: []int{i}, elem: n})
			}
		case f.Type.Kind() == reflect.Int || f.Type.Kind() == reflect.Float64:
			if f.Name == "Rounds" {
				continue // its own column, ahead of the stats
			}
			playerColumns = append(playerColumns, column{name: snake(f.Name), path: []int{i}, elem: -1, float: f.Type.Kind() == reflect.Float64})
		}
	}
}

func snake(s string) string {
	var b strings.Builder
	rs := []rune(s)
	for i, r := range rs {
		if unicode.IsUpper(r) {
			// A new word starts at an upper-case letter after a lower-case one, or before one
			// (TTDMsSum -> ttd_ms_sum, CSStopped -> cs_stopped).
			if i > 0 && (unicode.IsLower(rs[i-1]) || (i+1 < len(rs) && unicode.IsLower(rs[i+1]) && unicode.IsUpper(rs[i-1]))) {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// value reads a column from a PlayerStats (or a Counts embedded as one).
func (c column) value(v reflect.Value) any {
	f := v.FieldByIndex(c.path)
	if c.elem >= 0 {
		f = f.Index(c.elem)
	}
	if c.float {
		return f.Float()
	}
	return f.Int()
}

// set writes a scanned value back.
func (c column) set(v reflect.Value, x float64) {
	f := v.FieldByIndex(c.path)
	if c.elem >= 0 {
		f = f.Index(c.elem)
	}
	if c.float {
		f.SetFloat(x)
	} else {
		f.SetInt(int64(x + 0.5))
	}
}

func columnDDL(cols []column) string {
	var b strings.Builder
	for _, c := range cols {
		typ := "INTEGER"
		if c.float {
			typ = "REAL"
		}
		b.WriteString(",\n\t\t" + c.name + " " + typ + " NOT NULL DEFAULT 0")
	}
	return b.String()
}
