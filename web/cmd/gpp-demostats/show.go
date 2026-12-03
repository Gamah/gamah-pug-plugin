package main

import (
	"fmt"
	"io"

	"github.com/Gamah/gamah-pug-plugin/web/internal/demostats"
)

// show prints one demo's analysis without touching any database.
func show(w io.Writer, r *demostats.Result) {
	fmt.Fprintf(w, "%s, %d live rounds, %.0f tick\n", r.Map, len(r.Rounds), r.TickRate)
	fmt.Fprintf(w, "%-18s %3s %3s %3s %5s %4s %6s %6s %6s %6s %6s %6s %6s %6s\n", "player", "K", "D", "A",
		"ADR", "KAST", "xhair", "snap", "ttd", "track", "spray", "recov", "clean", "cstr")
	for _, p := range r.Players {
		fmt.Fprintf(w, "%-18.18s %3d %3d %3d %5.1f %3.0f%% %5.1f° %4.0fms %4.0fms %5.1f%% %5.2f° %4.0fms %5.1f%% %5.1f%%\n",
			p.Name, p.Kills, p.Deaths, p.Assists, div(float64(p.Damage), p.Rounds),
			100*div(float64(p.KASTRounds), p.Rounds), div(p.CrosshairDegSum, p.CrosshairN),
			div(p.SnapMsSum, p.SnapN), div(p.TTDMsSum, p.TTDN), 100*div(float64(p.TrackOn), p.TrackTicks),
			div(p.SprayDegSum, p.SprayShots), div(p.RecoverMsSum, p.RecoverN),
			100*div(float64(p.CleanShots), p.CleanEligible), 100*div(float64(p.CSStopped), p.CSEligible))
	}
}

func div(a float64, b int) float64 {
	if b == 0 {
		return 0
	}
	return a / float64(b)
}
