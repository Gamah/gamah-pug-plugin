package demostats

import (
	"math"
	"strings"
	"time"
	"unicode"
)

// Candidate is what LinkDemo needs to know about a match in gpp.db.
type Candidate struct {
	ID           int64
	Map          string
	Team1, Team2 string
	EndedAt      string // "s" format UTC; empty while unfinished
	Demo         string // the file the plugin recorded for it, if any
}

// LinkDemo finds the match a demo file belongs to, or 0.
//
// The plugin records the file name on the match, and that wins. A demo older than that column is
// matched by name: the default demo_name_format is "{TIME}_{MAP}_{TEAM1}_vs_{TEAM2}", with {TIME}
// the server's local time when the match ended. So a match fits if its map and both teams give the
// file's name after the time, and of those the one that ended nearest that time is it. The time is
// local and ended_at is UTC, so it only ranks; it never rules a match out.
func LinkDemo(file string, matches []Candidate) int64 {
	for _, m := range matches {
		if m.Demo == file {
			return m.ID
		}
	}
	stamp, rest, ok := strings.Cut(strings.TrimSuffix(file, ".dem"), "_")
	if !ok {
		return 0
	}
	when, err := time.Parse("20060102-150405", stamp)
	if err != nil {
		return 0
	}
	var best int64
	bestGap := math.Inf(1)
	for _, m := range matches {
		if m.Demo != "" || m.EndedAt == "" || rest != sanitize(m.Map+"_"+m.Team1+"_vs_"+m.Team2) {
			continue
		}
		ended, err := time.Parse("2006-01-02T15:04:05", m.EndedAt)
		if err != nil {
			continue
		}
		if gap := math.Abs(ended.Sub(when).Hours()); gap < bestGap {
			best, bestGap = m.ID, gap
		}
	}
	return best
}

// sanitize is MatchRules.DemoFileName's: spaces to underscores, then only letters, digits, '-', '_'
// and '.'. char.IsLetterOrDigit is Unicode-aware, and so is this.
func sanitize(s string) string {
	var b strings.Builder
	for _, r := range strings.ReplaceAll(s, " ", "_") {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
