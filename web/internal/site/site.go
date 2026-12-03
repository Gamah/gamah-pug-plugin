// Package site is the stats site: match history, player profiles and the demo files, read from the
// plugin's gpp.db and the demo parser's stats database. It writes nothing anywhere.
package site

import (
	"database/sql"
	"embed"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/Gamah/gamah-pug-plugin/web/assets"
	"github.com/Gamah/gamah-pug-plugin/web/internal/gppdb"
	"github.com/Gamah/gamah-pug-plugin/web/internal/statsdb"
)

//go:embed templates/*.html
var templateFS embed.FS

// Server holds where things are. Both databases are opened per request: the plugin replaces its
// snapshot by renaming a new file over it, and a connection held open would keep reading the old one.
type Server struct {
	GPP   string    // the plugin's stats_snapshot
	Stats string    // gpp-demostats' database; may be empty or not yet exist
	Demos DemoStore // may be unconfigured
	pages map[string]*template.Template
}

func New(gpp, stats, demos string) (*Server, error) {
	s := &Server{GPP: gpp, Stats: stats, Demos: DemoStore{Dir: demos}, pages: map[string]*template.Template{}}
	for _, name := range []string{"matches", "demos", "notfound", "stats"} {
		t, err := template.ParseFS(templateFS, "templates/base.html", "templates/"+name+".html")
		if err != nil {
			return nil, err
		}
		s.pages[name] = t
	}
	return s, nil
}

// Handler is every route.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /site.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.Write(assets.CSS)
	})
	mux.HandleFunc("GET /{$}", s.matches)
	mux.HandleFunc("GET /match/{id}", s.match)
	mux.HandleFunc("GET /match/{id}/player/{steam}", s.matchPlayer)
	mux.HandleFunc("GET /players", s.players)
	mux.HandleFunc("GET /player/{steam}", s.player)
	mux.HandleFunc("GET /demos", s.demos)
	mux.HandleFunc("GET /demos/{name}", s.demoFile)
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { s.notFound(w, "No such page.") })
	return mux
}

type page struct {
	Title, Nav string
	Body       any
}

func (s *Server) render(w http.ResponseWriter, status int, name string, p page) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.pages[name].ExecuteTemplate(w, "base", p); err != nil {
		log.Printf("render %s: %v", name, err)
	}
}

func (s *Server) notFound(w http.ResponseWriter, what string) {
	s.render(w, http.StatusNotFound, "notfound", page{Title: "Not found", Body: what})
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	log.Printf("error: %v", err)
	http.Error(w, "the stats database could not be read", http.StatusInternalServerError)
}

func (s *Server) openGPP() (*sql.DB, error) { return gppdb.Open(s.GPP) }

// openStats is nil, without an error, when there is no demo database yet: the site works without one.
func (s *Server) openStats() (*sql.DB, error) {
	if s.Stats == "" {
		return nil, nil
	}
	if _, err := os.Stat(s.Stats); err != nil {
		return nil, nil
	}
	return statsdb.OpenRead(s.Stats)
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	db, err := s.openGPP()
	if err == nil {
		defer db.Close()
		err = gppdb.Ping(db)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	fmt.Fprintln(w, "ok")
}

// stamp renders the plugin's UTC timestamps with the zone named: the box runs local time, and a
// scoreboard an hour out is the kind of wrong nobody reports.
func stamp(utc string) string {
	t, err := time.Parse("2006-01-02T15:04:05", utc)
	if err != nil {
		return utc
	}
	return t.Format("2006-01-02 15:04") + " UTC"
}

func parseSteam(s string) (uint64, bool) {
	v, err := strconv.ParseUint(s, 10, 64)
	return v, err == nil && v != 0
}
