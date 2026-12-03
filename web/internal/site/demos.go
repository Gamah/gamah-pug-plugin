package site

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Gamah/gamah-pug-plugin/web/internal/statsdb"
)

// DemoStore is the demo directory, if there is one.
type DemoStore struct{ Dir string }

type demoFile struct {
	Name     string
	Bytes    int64
	Modified time.Time
}

var demoExts = []string{".dem", ".bz2", ".zip"}

func (d DemoStore) list() []demoFile {
	if d.Dir == "" {
		return nil
	}
	entries, err := os.ReadDir(d.Dir)
	if err != nil {
		return nil
	}
	var out []demoFile
	for _, e := range entries {
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if e.IsDir() || !contains(demoExts, ext) {
			continue
		}
		info, err := os.Stat(filepath.Join(d.Dir, e.Name()))
		if err != nil {
			continue
		}
		out = append(out, demoFile{e.Name(), info.Size(), info.ModTime()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Modified.After(out[j].Modified) })
	return out
}

// resolve never joins a name from a URL onto the directory: it is matched against what is actually
// on disk, so "../../etc/passwd" cannot name a file this never listed.
func (d DemoStore) resolve(name string) string {
	for _, f := range d.list() {
		if f.Name == name {
			return filepath.Join(d.Dir, f.Name)
		}
	}
	return ""
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func size(b int64) string {
	switch {
	case b < 1<<10:
		return fmt.Sprintf("%d B", b)
	case b < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(b)/(1<<10))
	case b < 1<<30:
		return fmt.Sprintf("%.1f MB", float64(b)/(1<<20))
	}
	return fmt.Sprintf("%.2f GB", float64(b)/(1<<30))
}

var statusText = map[string]string{
	statsdb.StatusOK:        "parsed",
	statsdb.StatusMismatch:  "rounds disagree with the score",
	statsdb.StatusUnmatched: "no match found",
	statsdb.StatusStub:      "empty recording",
	statsdb.StatusError:     "would not parse",
	statsdb.StatusBots:      "bot match, skipped",
}

func (s *Server) demos(w http.ResponseWriter, r *http.Request) {
	type row struct {
		File, Size, When, Status, Note string
		MatchID                        int64
	}
	body := struct {
		Configured bool
		Rows       []row
	}{Configured: s.Demos.Dir != ""}
	parsed := map[string]statsdb.Demo{}
	if db, err := s.openStats(); err == nil && db != nil {
		parsed, _ = statsdb.Demos(db)
		db.Close()
	}
	for _, f := range s.Demos.list() {
		rw := row{File: f.Name, Size: size(f.Bytes), When: f.Modified.UTC().Format("2006-01-02 15:04") + " UTC",
			Status: "not parsed yet"}
		if d, ok := parsed[f.Name]; ok {
			rw.MatchID, rw.Note = d.MatchID, d.Note
			rw.Status = statusText[d.Status]
		}
		body.Rows = append(body.Rows, rw)
	}
	s.render(w, http.StatusOK, "demos", page{Title: "Demos", Nav: "demos", Body: body})
}

func (s *Server) demoFile(w http.ResponseWriter, r *http.Request) {
	path := s.Demos.resolve(r.PathValue("name"))
	if path == "" {
		s.notFound(w, "No such demo.")
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(path)))
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeFile(w, r, path)
}
