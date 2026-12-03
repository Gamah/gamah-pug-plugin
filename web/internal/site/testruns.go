package site

import (
	"database/sql"

	"github.com/Gamah/gamah-pug-plugin/web/internal/gppdb"
	"github.com/Gamah/gamah-pug-plugin/web/internal/statsdb"
)

// minPlayers is the fewest humans a match needs to count when no demo says otherwise. Every bot run
// and walk-through on record has five or fewer, every real pug twelve or more.
const minPlayers = 6

// testRuns is the matches left out of every list and total: those whose demo shows bots in a live
// round, and short-handed ones that no clean demo vouches for. A test run's own page still opens.
func (s *Server) testRuns(gpp *sql.DB) []int64 {
	short, _ := gppdb.ShortHanded(gpp, minPlayers)
	ok, bots := map[int64]bool{}, []int64{}
	if sdb, _ := s.openStats(); sdb != nil {
		if ds, err := statsdb.Demos(sdb); err == nil {
			for _, d := range ds {
				switch {
				case d.MatchID == 0:
				case d.Status == statsdb.StatusOK:
					ok[d.MatchID] = true
				case d.Status == statsdb.StatusBots:
					bots = append(bots, d.MatchID)
				}
			}
		}
		sdb.Close()
	}
	out := bots
	for _, id := range short {
		if !ok[id] {
			out = append(out, id)
		}
	}
	return out
}
