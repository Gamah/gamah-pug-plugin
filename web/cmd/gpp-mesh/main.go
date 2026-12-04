// gpp-mesh writes a map's sight-blocking collision mesh out of its map vpk.
//
//	gpp-mesh -vpk game/csgo/maps/de_dust2.vpk -o de_dust2.mesh
//	gpp-mesh -vpk steamapps/workshop/content/730/3070960099/3070960099.vpk -dir meshes/
//
// A workshop item names its own map, so -map is only needed when an item carries more than one.
// The default output is <map>.mesh under -dir, which is the name demos give the map.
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
	name := flag.String("map", "", "map name, e.g. de_dust2 (default: the vpk's base name, or the map a workshop item carries)")
	out := flag.String("o", "", "output mesh (default: <dir>/<map>.mesh)")
	dir := flag.String("dir", ".", "output directory, when -o is not given")
	dropTags := flag.String("drop-tags", strings.Join(extract.DefaultFilter.DropTags, ","), "InteractAs tags that do not block sight")
	dropSurf := flag.String("drop-surfaces", strings.Join(extract.DefaultFilter.DropSurfaces, ","), "surface properties that do not block sight")
	flag.Parse()
	if *vpk == "" {
		flag.Usage()
		os.Exit(2)
	}
	f := extract.Filter{DropTags: split(*dropTags), DropSurfaces: split(*dropSurf)}
	res, mapName, err := extract.FromVPK(*vpk, *name, f)
	if err != nil {
		log.Fatal(err)
	}
	if *out == "" {
		*out = filepath.Join(*dir, mapName+".mesh")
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
	fmt.Fprintf(os.Stderr, "%s: %d triangles -> %s\n", mapName, len(res.Tris), *out)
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
