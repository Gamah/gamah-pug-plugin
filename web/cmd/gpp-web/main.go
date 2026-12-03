// gpp-web is the stats site. It reads GPP_DB (the plugin's stats_snapshot), and optionally
// GPP_STATS (gpp-demostats' database) and GPP_DEMOS (the demo directory), and listens on
// GPP_LISTEN (default 127.0.0.1:5057).
package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"github.com/Gamah/gamah-pug-plugin/web/internal/site"
)

func main() {
	gpp := os.Getenv("GPP_DB")
	if gpp == "" {
		log.Fatal("GPP_DB must point at the plugin's stats_snapshot")
	}
	s, err := site.New(gpp, os.Getenv("GPP_STATS"), os.Getenv("GPP_DEMOS"))
	if err != nil {
		log.Fatal(err)
	}
	addr := os.Getenv("GPP_LISTEN")
	if addr == "" {
		addr = "127.0.0.1:5057"
	}
	srv := &http.Server{Addr: addr, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	log.Printf("listening on %s", addr)
	log.Fatal(srv.ListenAndServe())
}
