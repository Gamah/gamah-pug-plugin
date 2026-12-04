package main

import (
	"errors"
	"io/fs"
	"log"
	"path/filepath"

	"github.com/Gamah/gamah-pug-plugin/web/internal/visibility"
)

// meshes loads <dir>/<map>.mesh, keeping the last one: a backfill walks demos in date order, so a
// map played twice running is loaded once, and only one map's BVH is ever held.
type meshes struct {
	dir  string // "" when GPP_MESHES is unset
	name string
	mesh *visibility.Mesh
}

// get returns the map's mesh, or nil when there is none: sightings then fall back to the spotted
// flag, which is what the log line says.
func (m *meshes) get(mapName string) *visibility.Mesh {
	if m.dir == "" || mapName == "" {
		return nil
	}
	if mapName == m.name {
		return m.mesh
	}
	m.name, m.mesh = mapName, nil
	mesh, err := visibility.Load(filepath.Join(m.dir, mapName+".mesh"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		log.Printf("  no mesh for %s: sightings from the spotted flag", mapName)
	case err != nil:
		log.Printf("  mesh for %s: %v; sightings from the spotted flag", mapName, err)
	default:
		m.mesh = mesh
	}
	return m.mesh
}
