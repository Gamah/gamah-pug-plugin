package demostats

import (
	"math"

	"github.com/golang/geo/r3"
)

// ViewDir is the unit vector for Source view angles. Pitch is positive looking down.
func ViewDir(pitch, yaw float64) r3.Vector {
	p, y := pitch*math.Pi/180, yaw*math.Pi/180
	return r3.Vector{X: math.Cos(p) * math.Cos(y), Y: math.Cos(p) * math.Sin(y), Z: -math.Sin(p)}
}

// AngleDeg is the angle between two directions, in degrees.
func AngleDeg(a, b r3.Vector) float64 {
	na, nb := a.Norm(), b.Norm()
	if na == 0 || nb == 0 {
		return 0
	}
	c := a.Dot(b) / (na * nb)
	return math.Acos(math.Max(-1, math.Min(1, c))) * 180 / math.Pi
}

// Body geometry, in Hammer units, relative to the eye position the demo gives. A standing player's
// eye is 64 units above the feet; the waist is roughly 30 below the eye.
const (
	waistBelowEye = 30.0
	onTargetUnits = 12.0 // a crosshair this close to the waist-to-head axis is on the body
)

// MissUnits is how far the line of sight from eye along dir passes from target's body, taken as the
// segment from the target's eye down to its waist. A target behind the viewer is infinitely far.
func MissUnits(eye, dir, target r3.Vector) float64 {
	best := math.Inf(1)
	d := dir.Normalize()
	for i := 0; i <= 4; i++ {
		p := target.Sub(r3.Vector{Z: waistBelowEye * float64(i) / 4})
		v := p.Sub(eye)
		along := v.Dot(d)
		if along <= 0 {
			continue
		}
		best = math.Min(best, v.Sub(d.Mul(along)).Norm())
	}
	return best
}

// OnTarget reports whether a crosshair at eye/dir is on the body of a player whose eye is at target.
func OnTarget(eye, dir, target r3.Vector) bool {
	return MissUnits(eye, dir, target) <= onTargetUnits
}
