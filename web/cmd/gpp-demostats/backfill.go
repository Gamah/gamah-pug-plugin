package main

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/Gamah/gamah-pug-plugin/web/internal/demostats"
	"github.com/Gamah/gamah-pug-plugin/web/internal/gppdb"
	"github.com/Gamah/gamah-pug-plugin/web/internal/statsdb"
)

// A demo smaller than this is one of the engine's empty recordings (a ~110 KB header): see the
// server repo's notes on tv_record. It is marked without being parsed.
const stubBytes = 1 << 20

type config struct {
	gppDB, demos, stats string
	meshes              string // optional
}

func configFromEnv() (config, error) {
	c := config{gppDB: os.Getenv("GPP_DB"), demos: os.Getenv("GPP_DEMOS"), stats: os.Getenv("GPP_STATS"),
		meshes: os.Getenv("GPP_MESHES")}
	if c.gppDB == "" || c.demos == "" || c.stats == "" {
		return c, fmt.Errorf("GPP_DB, GPP_DEMOS and GPP_STATS must all be set")
	}
	return c, nil
}

func backfill(cfg config, only string, reparse, dry bool) error {
	// One run at a time: the unit is started on every new demo, and two parsers writing one match
	// would each delete the other's rows.
	lock, err := os.OpenFile(cfg.stats+".lock", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		log.Printf("another backfill is running; leaving it to that one")
		return nil
	}

	gdb, err := gppdb.Open(cfg.gppDB)
	if err != nil {
		return err
	}
	defer gdb.Close()
	all, err := gppdb.AllMatches(gdb)
	if err != nil {
		return fmt.Errorf("reading %s: %w", cfg.gppDB, err)
	}
	byID := map[int64]gppdb.Match{}
	var cands []demostats.Candidate
	for _, m := range all {
		byID[m.ID] = m
		cands = append(cands, demostats.Candidate{ID: m.ID, Map: m.Map, Team1: m.Team1, Team2: m.Team2,
			EndedAt: m.EndedAt, Demo: m.Demo})
	}

	sdb, err := statsdb.OpenWrite(cfg.stats)
	if err != nil {
		return err
	}
	defer sdb.Close()
	done, err := statsdb.Demos(sdb)
	if err != nil {
		return err
	}
	floors, err := statsdb.Floors(sdb)
	if err != nil {
		return err
	}

	ms := &meshes{dir: cfg.meshes}
	entries, err := os.ReadDir(cfg.demos)
	if err != nil {
		return err
	}
	// Oldest first, so the weapon floors build up in the order the matches were played.
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".dem") || (only != "" && name != only) {
			continue
		}
		info, err := os.Stat(filepath.Join(cfg.demos, name)) // follows a symlink, as Info does not
		if err != nil {
			continue
		}
		d := statsdb.Demo{File: name, Size: info.Size(), MatchID: demostats.LinkDemo(name, cands)}
		prev, seen := done[name]
		fresh := seen && prev.Version == statsdb.Version && prev.Size == d.Size && prev.MatchID == d.MatchID
		if fresh && !reparse && prev.Status != statsdb.StatusUnmatched {
			continue
		}
		switch {
		case d.MatchID == 0:
			d.Status = statsdb.StatusUnmatched
		case d.Size < stubBytes:
			d.Status, d.Note = statsdb.StatusStub, "an empty recording"
		}
		if d.Status != "" {
			if fresh && prev.Status == d.Status {
				continue
			}
			log.Printf("%s: %s", name, d.Status)
			if !dry {
				if err := statsdb.RecordStatus(sdb, d); err != nil {
					return err
				}
			}
			continue
		}
		m := byID[d.MatchID]
		log.Printf("%s: match %d (%s %d-%d), parsing", name, m.ID, m.Map, m.Score1, m.Score2)
		if dry {
			continue
		}
		if err := parseOne(sdb, filepath.Join(cfg.demos, name), d, m, floors, ms); err != nil {
			return err
		}
	}
	return nil
}

// parseOne parses one demo and stores it, or records why it was not stored. Only a database error
// is returned; a demo that will not parse is a status, so one bad file does not stop the backfill.
func parseOne(db *sql.DB, path string, d statsdb.Demo, m gppdb.Match, floors map[uint32]float64, ms *meshes) error {
	start := time.Now()
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	t, err := demostats.Parse(f)
	f.Close()
	if err != nil {
		d.Status, d.Note = statsdb.StatusError, err.Error()
		log.Printf("  %v", err)
		return statsdb.RecordStatus(db, d)
	}
	r := demostats.Analyze(t, floors, ms.get(t.Map))
	d.Map, d.Rounds = r.Map, len(r.Rounds)

	// The check that keeps wrong stats off the site: the match the demo found must be the match the
	// plugin scored. A mismatch stores nothing.
	want := m.Score1 + m.Score2
	switch {
	case r.BotRounds > 0:
		d.Status, d.Note = statsdb.StatusBots, fmt.Sprintf("bots played %d of %d live rounds", r.BotRounds, len(r.Rounds))
	case len(r.Rounds) == 0:
		d.Status, d.Note = statsdb.StatusStub, "no live rounds"
	case m.Finished() && len(r.Rounds) != want:
		d.Status, d.Note = statsdb.StatusMismatch, fmt.Sprintf("%d live rounds in the demo, the score says %d", len(r.Rounds), want)
	}
	if d.Status != "" {
		log.Printf("  %s: %s", d.Status, d.Note)
		return statsdb.RecordStatus(db, d)
	}
	if err := statsdb.Store(db, d, r); err != nil {
		return err
	}
	for def, v := range r.Floors {
		floors[def] = v
	}
	log.Printf("  ok: %d rounds, %d players, %.0fs", len(r.Rounds), len(r.Players), time.Since(start).Seconds())
	return nil
}
