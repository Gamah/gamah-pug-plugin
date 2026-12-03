// gpp-mesh writes a map's sight-blocking collision mesh out of its map vpk.
//
//	gpp-mesh -vpk game/csgo/maps/de_dust2.vpk -map de_dust2 -o de_dust2.mesh
//
// The output is awpy's AWMH v1 layout; see internal/visibility.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/Gamah/gamah-pug-plugin/web/internal/visibility"
	"github.com/Gamah/gamah-pug-plugin/web/internal/visibility/extract"
)

func main() {
	vpk := flag.String("vpk", "", "map vpk")
	name := flag.String("map", "", "map name, e.g. de_dust2 (default: the vpk's base name)")
	out := flag.String("o", "", "output mesh (default: <map>.mesh)")
	dropTags := flag.String("drop-tags", strings.Join(extract.DefaultFilter.DropTags, ","), "InteractAs tags that do not block sight")
	dropSurf := flag.String("drop-surfaces", strings.Join(extract.DefaultFilter.DropSurfaces, ","), "surface properties that do not block sight")
	flag.Parse()
	if *vpk == "" {
		flag.Usage()
		os.Exit(2)
	}
	if *name == "" {
		*name = strings.TrimSuffix(filepath.Base(*vpk), ".vpk")
	}
	if *out == "" {
		*out = *name + ".mesh"
	}
	f := extract.Filter{DropTags: split(*dropTags), DropSurfaces: split(*dropSurf)}
	res, err := extract.FromVPK(*vpk, *name, f)
	if err != nil {
		log.Fatal(err)
	}
	for _, g := range res.Groups {
		state := "keep"
		if g.Dropped {
			state = "drop"
		}
		fmt.Fprintf(os.Stderr, "%s %7d tris  group=%s tags=[%s] surface=%s\n", state, g.Tris, g.Group, g.Tags, g.Surface)
	}
	for k, n := range res.Skipped {
		if n > 0 {
			fmt.Fprintf(os.Stderr, "skipped %d %s (not triangulated)\n", n, k)
		}
	}
	if err := visibility.Write(*out, res.Tris); err != nil {
		log.Fatal(err)
	}
	fmt.Fprintf(os.Stderr, "%d triangles -> %s\n", len(res.Tris), *out)
}

func split(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
