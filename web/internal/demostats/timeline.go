// Package demostats turns a GOTV demo into per-player match statistics.
//
// It works in two halves. parse.go is the only file that knows about demoinfocs: it walks the demo
// once and records a Timeline of plain values. Everything else reads that Timeline and nothing else,
// so the arithmetic can be tested with a hand-built one.
package demostats

import "github.com/golang/geo/r3"

// Side is the side a player was on for a round.
type Side uint8

const (
	SideNone Side = iota
	SideT
	SideCT
)

// Player is one human in the demo. Index is their position in Timeline.Players and the bit they
// occupy in Sample.SpottedBy.
type Player struct {
	Index   int
	SteamID uint64
	Name    string
}

// Sample is one player's state on one recorded tick.
type Sample struct {
	Alive  bool
	Side   Side
	Eye    r3.Vector
	Origin r3.Vector // the feet
	Pitch  float64   // degrees, Source convention: positive looks down
	Yaw    float64   // degrees
	Weapon Weapon    // the active weapon
	// Bit i set: Players[i] has this player spotted, by the engine's own spotted state.
	SpottedBy uint64
}

// Frame is every player's sample at one tick. Samples is indexed like Timeline.Players and is
// grown as players appear, so a short slice means the later players had not connected yet.
type Frame struct {
	Tick    int
	Samples []Sample
}

// Shot is one bullet as the engine reported it (CMsgTEFireBullets).
type Shot struct {
	Tick    int
	Player  int // index into Timeline.Players
	Weapon  Weapon
	Dir     r3.Vector // direction the bullet left in, recoil included, before random spread
	Recoil  float64   // recoil_index: 0 on a first shot, counts up through a spray
	Inacc   float64   // the engine's inaccuracy for this shot: movement, jumping, bloom
	Ground  bool
	Ducking bool // mid-transition or ducked; crouched shots have a lower floor than standing ones
	Scoped  bool
}

// Hurt is one damage event between two players.
type Hurt struct {
	Tick     int
	Attacker int // -1 for the world
	Victim   int
	Damage   int // health actually removed, over-damage excluded
	Weapon   Weapon
}

// Kill is one death.
type Kill struct {
	Tick         int
	Killer       int // -1 for the world or a suicide by fall
	Victim       int
	Assister     int // -1 for none
	FlashAssist  bool
	Headshot     bool
	Weapon       Weapon
	Penetrated   int  // surfaces the killing bullet went through
	ThroughSmoke bool // the engine's own call: the killing bullet crossed a smoke
}

// Smoke is one smoke grenade's cloud, from when it bloomed to when it faded.
type Smoke struct {
	Start, End int // End 0: still up when the demo ended
	Pos        r3.Vector
}

// Flash is one player blinded by another's flashbang.
type Flash struct {
	Tick     int
	Attacker int
	Victim   int
	Seconds  float64
}

// Round is one round as the engine ran it. Warmup rounds and the knife round are in here too; the
// filter that keeps only the match is LiveRounds.
type Round struct {
	Start   int // round start tick
	End     int // round end tick; 0 if the demo ended mid-round
	Warmup  bool
	Winner  Side
	EndKind EndKind
}

// EndKind is how a round was won, coarse enough for a timeline.
type EndKind uint8

const (
	EndUnknown EndKind = iota
	EndElimination
	EndBomb
	EndDefuse
	EndTime
)

// Timeline is everything parse.go recorded.
type Timeline struct {
	TickRate    float64
	Map         string
	Players     []Player
	Frames      []Frame // only ticks outside warmup, freeze time and pauses
	Shots       []Shot
	Hurts       []Hurt
	Kills       []Kill
	Flashes     []Flash
	Smokes      []Smoke
	Rounds      []Round
	MatchStarts []int // ticks of begin_new_match
	WeaponNames map[uint32]string
	BotTicks    []int // recorded ticks with a bot alive on a team
}

// Ms converts a tick count to milliseconds.
func (t *Timeline) Ms(ticks int) float64 { return float64(ticks) * 1000 / t.TickRate }

// Ticks converts milliseconds to a tick count.
func (t *Timeline) Ticks(ms float64) int { return int(ms*t.TickRate/1000 + 0.5) }
