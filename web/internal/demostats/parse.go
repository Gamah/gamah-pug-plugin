package demostats

import (
	"fmt"
	"io"

	"github.com/golang/geo/r3"
	dem "github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/common"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/constants"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/events"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/msg"
	st "github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/sendtables"
)

// Players are read straight off the CCSPlayerController and CCSPlayerPawn entities rather than
// through demoinfocs' Player objects. Those go stale for a player who reconnects into another slot:
// on a real pug demo three of ten players had their kills and deaths attributed to someone else.
// A controller's slot is its entity index minus one, and it is what the engine keys everything by:
// an event's userid (low byte), and the bits of the spotted mask.
// [SOURCE: demoinfocs-golang v5.3.0 and CS2 1.42.0.1 demos, read and measured 2026-12-03]
const maxSlots = 64

// Pause flags on the game rules. GPP pauses with mp_pause_match; nothing moves while either is set,
// so those ticks would only pad tracking. [SOURCE: CS2 schema, CCSGameRules, read 2026-12-03]
var pauseProps = []string{"m_pGameRules.m_bGamePaused", "m_pGameRules.m_bMatchWaitingForResume"}

type slot struct {
	player int // Timeline.Players index
	ctrl   st.Entity
	pawn   st.Entity
}

type parser struct {
	p      dem.Parser
	t      *Timeline
	index  map[uint64]int // SteamID64 -> Players index
	slots  [maxSlots]slot // by slot; player -1 for empty, a bot or a spectator-only controller
	byPawn map[int]int    // pawn entity id -> Players index
	bots   bool           // a bot is on a team and alive this frame
	health map[int]int    // Players index -> health before the next hurt event
	smokes map[int]int    // grenade entity id -> open Timeline.Smokes index
}

// Parse reads a demo into a Timeline. It records every round, warmup and knife included; picking
// the match out is Analyze's job, which keeps this side free of rules.
func Parse(r io.Reader) (*Timeline, error) {
	ps := &parser{
		p:      dem.NewParser(r),
		t:      &Timeline{WeaponNames: map[uint32]string{}},
		index:  map[uint64]int{},
		byPawn: map[int]int{},
		health: map[int]int{},
		smokes: map[int]int{},
	}
	defer ps.p.Close()
	ps.register()
	if err := ps.p.ParseToEnd(); err != nil && err != dem.ErrUnexpectedEndOfDemo {
		return nil, fmt.Errorf("parse: %w", err)
	}
	ps.t.TickRate = ps.p.TickRate()
	if ps.t.TickRate <= 0 {
		return nil, fmt.Errorf("demo has no tick rate")
	}
	return ps.t, nil
}

func (ps *parser) tick() int { return ps.p.GameState().IngameTick() }

func (ps *parser) register() {
	p, t := ps.p, ps.t
	p.RegisterNetMessageHandler(func(m *msg.CSVCMsg_ServerInfo) { t.Map = m.GetMapName() })
	p.RegisterEventHandler(func(events.MatchStart) { t.MatchStarts = append(t.MatchStarts, ps.tick()) })
	p.RegisterEventHandler(func(events.RoundStart) {
		clear(ps.health)
		ps.endSmokes()
		t.Rounds = append(t.Rounds, Round{Start: ps.tick(), Warmup: p.GameState().IsWarmupPeriod()})
	})
	p.RegisterEventHandler(func(e events.RoundEnd) {
		if len(t.Rounds) == 0 || t.Rounds[len(t.Rounds)-1].End != 0 {
			return
		}
		ps.endSmokes()
		r := &t.Rounds[len(t.Rounds)-1]
		r.End = ps.tick()
		r.Warmup = r.Warmup || p.GameState().IsWarmupPeriod()
		r.Winner = side(e.Winner)
		r.EndKind = endKind(e.Reason)
	})
	p.RegisterEventHandler(func(events.FrameDone) { ps.frame() })
	p.RegisterEventHandler(func(e events.SmokeStart) {
		ps.smokes[e.GrenadeEntityID] = len(t.Smokes)
		t.Smokes = append(t.Smokes, Smoke{Start: ps.tick(), Pos: e.Position})
	})
	p.RegisterEventHandler(func(e events.SmokeExpired) {
		if i, ok := ps.smokes[e.GrenadeEntityID]; ok {
			t.Smokes[i].End = ps.tick()
			delete(ps.smokes, e.GrenadeEntityID)
		}
	})
	p.RegisterEventHandler(func(e events.GenericGameEvent) {
		switch e.Name {
		case "player_death":
			ps.death(e.Data)
		case "player_hurt":
			ps.hurt(e.Data)
		case "player_blind":
			ps.blind(e.Data)
		case "player_spawn":
			if v := ps.bySlot(e.Data["userid"]); v >= 0 {
				delete(ps.health, v)
			}
		}
	})
	p.RegisterNetMessageHandler(func(m *msg.CMsgTEFireBullets) { ps.shot(m) })
}

// endSmokes closes every cloud still up: a round's end clears the map.
func (ps *parser) endSmokes() {
	for id, i := range ps.smokes {
		ps.t.Smokes[i].End = ps.tick()
		delete(ps.smokes, id)
	}
}

// scan refreshes the slot table from the controllers.
func (ps *parser) scan() {
	gs := ps.p.GameState()
	ents := gs.Entities()
	clear(ps.byPawn)
	ps.bots = false
	for s := 0; s < maxSlots; s++ {
		ps.slots[s] = slot{player: -1}
		c := ents[s+1]
		if c == nil || c.ServerClass().Name() != "CCSPlayerController" {
			continue
		}
		steam := u64(c, "m_steamID")
		if steam == 0 { // a bot; SourceTV is one too, but it is never on a team
			if teamSide(u64(c, "m_iTeamNum")) != SideNone {
				pawn := gs.EntityByHandle(u64(c, "m_hPlayerPawn"))
				ps.bots = ps.bots || u64(pawn, "m_iHealth") > 0
			}
			continue
		}
		i, ok := ps.index[steam]
		if !ok {
			i = len(ps.t.Players)
			ps.index[steam] = i
			ps.t.Players = append(ps.t.Players, Player{Index: i, SteamID: steam})
		}
		if v, ok := c.PropertyValue("m_iszPlayerName"); ok && v.Any != nil {
			ps.t.Players[i].Name = v.String()
		}
		sl := slot{player: i, ctrl: c}
		if h := u64(c, "m_hPlayerPawn"); h != 0 && h != constants.InvalidEntityHandleSource2 {
			sl.pawn = gs.EntityByHandle(h)
		}
		if sl.pawn != nil {
			ps.byPawn[sl.pawn.ID()] = i
		}
		ps.slots[s] = sl
	}
}

// bySlot resolves an event's userid to a Players index, or -1.
func (ps *parser) bySlot(k *msg.CMsgSource1LegacyGameEventKeyT) int {
	if k == nil {
		return -1
	}
	s := evInt(k) & 0xff
	if s < 0 || s >= maxSlots {
		return -1
	}
	return ps.slots[s].player
}

func (ps *parser) frame() {
	ps.scan()
	gs := ps.p.GameState()
	if gs.IsWarmupPeriod() || gs.IsFreezetimePeriod() || paused(gs) {
		return
	}
	if ps.bots {
		ps.t.BotTicks = append(ps.t.BotTicks, ps.tick())
	}
	f := Frame{Tick: ps.tick(), Samples: make([]Sample, len(ps.t.Players))}
	any := false
	for _, sl := range ps.slots {
		if sl.player < 0 || sl.pawn == nil {
			continue
		}
		s := Sample{Side: teamSide(u64(sl.ctrl, "m_iTeamNum")), Alive: u64(sl.pawn, "m_iHealth") > 0}
		if s.Side == SideNone {
			continue
		}
		s.Origin = sl.pawn.Position()
		s.Eye = s.Origin.Add(r3.Vector{X: f64(sl.pawn, "m_vecX"), Y: f64(sl.pawn, "m_vecY"), Z: f64(sl.pawn, "m_vecZ")})
		if v, ok := sl.pawn.PropertyValue("m_angEyeAngles"); ok && v.Any != nil {
			a := v.R3Vec()
			s.Pitch, s.Yaw = a.X, a.Y
		}
		if w := gs.EntityByHandle(u64(sl.pawn, "m_pWeaponServices.m_hActiveWeapon")); w != nil {
			s.Weapon = ps.weaponByDef(u64(w, "m_iItemDefinitionIndex"))
		}
		mask := u64(sl.pawn, "m_bSpottedByMask.0000") | u64(sl.pawn, "m_bSpottedByMask.0001")<<32
		for b := 0; b < maxSlots; b++ {
			if mask&(1<<uint(b)) != 0 && ps.slots[b].player >= 0 {
				s.SpottedBy |= 1 << uint(ps.slots[b].player)
			}
		}
		f.Samples[sl.player] = s
		any = true
	}
	if any {
		ps.t.Frames = append(ps.t.Frames, f)
	}
}

func (ps *parser) shot(m *msg.CMsgTEFireBullets) {
	gs := ps.p.GameState()
	pawn := gs.EntityByHandle(uint64(m.GetPlayer()))
	if pawn == nil {
		return
	}
	i, ok := ps.byPawn[pawn.ID()]
	if !ok {
		return
	}
	a := m.GetAngles()
	s := Shot{
		Tick:    ps.tick(),
		Player:  i,
		Weapon:  ps.weaponByDef(uint64(m.GetItemDefIndex())),
		Dir:     ViewDir(float64(a.GetX()), float64(a.GetY())),
		Recoil:  float64(m.GetRecoilIndex()),
		Inacc:   float64(m.GetInaccuracy()),
		Scoped:  u64(pawn, "m_bIsScoped") != 0,
		Ducking: f64(pawn, "m_pMovementServices.m_flDuckAmount") > 0,
	}
	g := u64(pawn, "m_hGroundEntity")
	s.Ground = g != 0 && g != constants.InvalidEntityHandleSource2
	ps.t.Shots = append(ps.t.Shots, s)
}

func (ps *parser) hurt(d map[string]*msg.CMsgSource1LegacyGameEventKeyT) {
	v := ps.bySlot(d["userid"])
	if v < 0 {
		return
	}
	after := evInt(d["health"])
	before, ok := ps.health[v]
	if !ok {
		before = 100
	}
	ps.health[v] = after
	dmg := evInt(d["dmg_health"])
	// dmg_health includes over-damage on a killing blow; what was actually removed is the drop.
	if dmg > before-after {
		dmg = before - after
	}
	h := Hurt{Tick: ps.tick(), Attacker: ps.bySlot(d["attacker"]), Victim: v, Damage: dmg,
		Weapon: ps.weaponByName(d["weapon"].GetValString())}
	ps.t.Hurts = append(ps.t.Hurts, h)
}

func (ps *parser) death(d map[string]*msg.CMsgSource1LegacyGameEventKeyT) {
	v := ps.bySlot(d["userid"])
	if v < 0 {
		return
	}
	k := Kill{Tick: ps.tick(), Killer: ps.bySlot(d["attacker"]), Victim: v, Assister: ps.bySlot(d["assister"]),
		FlashAssist: d["assistedflash"].GetValBool(), Headshot: d["headshot"].GetValBool(),
		Weapon: ps.weaponByName(d["weapon"].GetValString()), Penetrated: evInt(d["penetrated"]),
		ThroughSmoke: d["thrusmoke"].GetValBool()}
	if k.Killer == v {
		k.Killer = -1
	}
	ps.t.Kills = append(ps.t.Kills, k)
}

func (ps *parser) blind(d map[string]*msg.CMsgSource1LegacyGameEventKeyT) {
	v, a := ps.bySlot(d["userid"]), ps.bySlot(d["attacker"])
	if v < 0 || a < 0 {
		return
	}
	ps.t.Flashes = append(ps.t.Flashes, Flash{Tick: ps.tick(), Attacker: a, Victim: v,
		Seconds: float64(d["blind_duration"].GetValFloat())})
}

func (ps *parser) weaponByDef(def uint64) Weapon {
	eq, ok := common.EquipmentIndexMapping[def]
	if !ok {
		return Weapon{}
	}
	return weaponOf(eq, ps.t.WeaponNames)
}

func (ps *parser) weaponByName(name string) Weapon {
	return weaponOf(common.MapEquipment(name), ps.t.WeaponNames)
}

func paused(gs dem.GameState) bool {
	rules := gs.Rules()
	if rules == nil || rules.Entity() == nil {
		return false
	}
	for _, name := range pauseProps {
		if u64(rules.Entity(), name) != 0 {
			return true
		}
	}
	return false
}

// evInt reads an integer event key whatever width the event descriptor gave it.
func evInt(k *msg.CMsgSource1LegacyGameEventKeyT) int {
	if k == nil {
		return 0
	}
	switch k.GetType() {
	case 3:
		return int(k.GetValLong())
	case 4:
		return int(k.GetValShort())
	case 5:
		return int(k.GetValByte())
	case 7:
		return int(k.GetValUint64())
	}
	return int(k.GetValShort())
}

// u64 reads an integer or bool property of any width, 0 when it is missing.
func u64(e st.Entity, name string) uint64 {
	if e == nil {
		return 0
	}
	v, ok := e.PropertyValue(name)
	if !ok || v.Any == nil {
		return 0
	}
	switch x := v.Any.(type) {
	case uint64:
		return x
	case uint32:
		return uint64(x)
	case int32:
		return uint64(uint32(x))
	case int64:
		return uint64(x)
	case uint8:
		return uint64(x)
	case uint16:
		return uint64(x)
	case bool:
		if x {
			return 1
		}
	}
	return 0
}

func f64(e st.Entity, name string) float64 {
	v, ok := e.PropertyValue(name)
	if !ok || v.Any == nil {
		return 0
	}
	if x, ok := v.Any.(float32); ok {
		return float64(x)
	}
	return 0
}

func teamSide(n uint64) Side {
	switch n {
	case 2:
		return SideT
	case 3:
		return SideCT
	}
	return SideNone
}

func side(team common.Team) Side { return teamSide(uint64(team)) }

func endKind(r events.RoundEndReason) EndKind {
	switch r {
	case events.RoundEndReasonTargetBombed:
		return EndBomb
	case events.RoundEndReasonBombDefused:
		return EndDefuse
	case events.RoundEndReasonTargetSaved:
		return EndTime
	case events.RoundEndReasonCTWin, events.RoundEndReasonTerroristsWin:
		return EndElimination
	}
	return EndUnknown
}

// defOf is the reverse of demoinfocs' item definition table, so that a weapon met by name (in an
// event) and by index (on an entity or a shot) gets the same key.
var defOf = func() map[common.EquipmentType]uint32 {
	m := map[common.EquipmentType]uint32{}
	for def, eq := range common.EquipmentIndexMapping {
		if d, ok := m[eq]; !ok || uint32(def) < d {
			m[eq] = uint32(def)
		}
	}
	return m
}()

func weaponOf(eq common.EquipmentType, names map[uint32]string) Weapon {
	w := Weapon{Def: defOf[eq]}
	if w.Def != 0 {
		names[w.Def] = eq.String()
	}
	switch eq.Class() {
	case common.EqClassPistols:
		w.Class = ClassPistol
	case common.EqClassSMG:
		w.Class = ClassSMG
	case common.EqClassHeavy:
		if eq == common.EqM249 || eq == common.EqNegev {
			w.Class = ClassMG
		} else {
			w.Class = ClassShotgun
		}
	case common.EqClassRifle:
		switch eq {
		case common.EqAWP, common.EqScout, common.EqScar20, common.EqG3SG1:
			w.Class = ClassSniper
		default:
			w.Class = ClassRifle
		}
	case common.EqClassEquipment:
		if eq == common.EqKnife {
			w.Class = ClassKnife
		}
	case common.EqClassGrenade:
		if eq == common.EqHE || eq == common.EqMolotov || eq == common.EqIncendiary {
			w.Class = ClassGrenade
		}
	}
	return w
}
