package main

import (
	"fmt"
	"io"
	"sort"
	"strings"
)

// matrix counts samples of one mesh signal against the spotted flag.
type matrix struct{ both, onlySig, onlySpot, neither int }

func (m *matrix) add(sig, spot bool) {
	switch {
	case sig && spot:
		m.both++
	case sig:
		m.onlySig++
	case spot:
		m.onlySpot++
	default:
		m.neither++
	}
}

func (m matrix) print(w io.Writer, name string) {
	n := m.both + m.onlySig + m.onlySpot + m.neither
	pct := func(k int) string { return fmt.Sprintf("%6.2f%%", 100*float64(k)/float64(max(n, 1))) }
	prec := float64(m.both) / float64(max(m.both+m.onlySig, 1))
	rec := float64(m.both) / float64(max(m.both+m.onlySpot, 1))
	fmt.Fprintf(w, "  %-24s agree %s | both %s  mesh-only %s  spotted-only %s  neither %s | P(spot|mesh) %.3f  P(mesh|spot) %.3f\n",
		name, pct(m.both+m.neither), pct(m.both), pct(m.onlySig), pct(m.onlySpot), pct(m.neither), prec, rec)
}

// episode tracks one pair's sighting episode for one mesh signal: it opens
// when either that signal or the spotted flag turns true after both were false
// for at least the gap, and closes after both have been false that long again.
type episode struct {
	open                bool
	firstSig, firstSpot int // ticks, -1 if not yet
	lastSig, lastSpot   int
	lastTrue            int
}

type timing struct {
	onMs, offMs       []float64 // spotted minus mesh: first true tick, last true tick
	onlySig, onlySpot int
	onlySigMs         []float64 // how long the mesh saw, in episodes the flag never fired
}

func (e *episode) step(tick int, sig, spot bool, gapTicks int, tickMs float64, out *timing) {
	if e.open && !sig && !spot && tick-e.lastTrue >= gapTicks {
		e.close(tickMs, out)
	}
	if !sig && !spot {
		return
	}
	if !e.open {
		*e = episode{open: true, firstSig: -1, firstSpot: -1}
	}
	e.lastTrue = tick
	if sig {
		if e.firstSig < 0 {
			e.firstSig = tick
		}
		e.lastSig = tick
	}
	if spot {
		if e.firstSpot < 0 {
			e.firstSpot = tick
		}
		e.lastSpot = tick
	}
}

func (e *episode) close(tickMs float64, out *timing) {
	if !e.open {
		return
	}
	switch {
	case e.firstSig >= 0 && e.firstSpot >= 0:
		out.onMs = append(out.onMs, float64(e.firstSpot-e.firstSig)*tickMs)
		out.offMs = append(out.offMs, float64(e.lastSpot-e.lastSig)*tickMs)
	case e.firstSig >= 0:
		out.onlySig++
		out.onlySigMs = append(out.onlySigMs, float64(e.lastSig-e.firstSig)*tickMs)
	case e.firstSpot >= 0:
		out.onlySpot++
	}
	e.open = false
}

func quantiles(xs []float64) string {
	d := append([]float64(nil), xs...)
	sort.Float64s(d)
	q := func(p float64) float64 {
		if len(d) == 0 {
			return 0
		}
		return d[min(len(d)-1, int(p*float64(len(d))))]
	}
	return fmt.Sprintf("p10 %.0f  p25 %.0f  median %.0f  p75 %.0f  p90 %.0f", q(.1), q(.25), q(.5), q(.75), q(.9))
}

func histogram(xs []float64) string {
	edges := []float64{-1000, -250, -100, -20, 20, 100, 250, 1000}
	labels := []string{"<-1s", "-1s..-250", "-250..-100", "-100..-20", "+-20", "20..100", "100..250", "250..1s", ">1s"}
	counts := make([]int, len(labels))
	for _, x := range xs {
		counts[sort.SearchFloat64s(edges, x)]++
	}
	var b strings.Builder
	for i, l := range labels {
		fmt.Fprintf(&b, " %s:%d", l, counts[i])
	}
	return b.String()
}

func (t timing) print(w io.Writer, name string) {
	fmt.Fprintf(w, "  %-24s episodes with both %d, mesh only %d, spotted only %d\n", name, len(t.onMs), t.onlySig, t.onlySpot)
	fmt.Fprintf(w, "  %-24s on:  %s |%s\n", "", quantiles(t.onMs), histogram(t.onMs))
	fmt.Fprintf(w, "  %-24s off: %s |%s\n", "", quantiles(t.offMs), histogram(t.offMs))
	fmt.Fprintf(w, "  %-24s mesh-only episode length: %s\n", "", quantiles(t.onlySigMs))
}
