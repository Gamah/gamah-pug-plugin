package demostats

// Counts are the stats that make sense per gun as well as per player. Everything is a sum or a count
// rather than an average, so matches and guns add together and divide once.
type Counts struct {
	Kills, Headshots, Damage int

	Shots, Hits int // guns other than shotguns, whose pellets each count as a hit

	Engagements     int
	CrosshairDegSum float64
	CrosshairN      int
	SnapMsSum       float64
	SnapN           int
	TTDMsSum        float64
	TTDN            int
	TrackOn         int
	TrackTicks      int

	Sprays       int
	SprayDegSum  float64
	SprayShots   int
	RecoverMsSum float64
	RecoverN     int
	RecoverMiss  int

	CleanShots, CleanEligible int
	CSStopped, CSEligible     int
}

// PlayerStats is one player's match.
type PlayerStats struct {
	SteamID uint64
	Name    string
	Rounds  int
	Counts

	Deaths, Assists             int
	UtilDamage                  int
	KASTRounds                  int
	OpeningKills, OpeningDeaths int
	TradeKills, TradedDeaths    int
	ClutchesPlayed, ClutchesWon int
	Multi                       [6]int // Multi[n]: rounds with n kills, n = 2..5
	FlashAssists                int
	EnemiesFlashed              int
	FlashSeconds                float64

	Weapons map[uint32]*Counts // by item definition index
}

// add applies f to the player's totals and to their line for the weapon.
func (p *PlayerStats) add(w Weapon, f func(*Counts)) {
	f(&p.Counts)
	if w.Def == 0 {
		return
	}
	if p.Weapons == nil {
		p.Weapons = map[uint32]*Counts{}
	}
	c := p.Weapons[w.Def]
	if c == nil {
		c = &Counts{}
		p.Weapons[w.Def] = c
	}
	f(c)
}

// PlayerRound is one player's line in one live round.
type PlayerRound struct {
	Round    int // 1-based, counted over live rounds only
	SteamID  uint64
	Side     Side
	Kills    int
	Assists  int
	Damage   int
	Died     bool
	Traded   bool
	KAST     bool
	Opening  int // +1 opening kill, -1 opening death
	Clutch   int // enemies faced when left last alive, 0 for none
	ClutchOK bool
}

// RoundResult is one live round.
type RoundResult struct {
	Number  int
	Winner  Side
	EndKind EndKind
}

// Result is the whole analysis of one demo.
type Result struct {
	Map          string
	TickRate     float64
	Rounds       []RoundResult
	Players      []*PlayerStats
	PlayerRounds []PlayerRound
	WeaponNames  map[uint32]string
	// Live rounds a bot played in. GPP writes no row for a bot and keeps count_bots off, so a real
	// pug has none: any at all means a `!pug test` run, whose stats are not anybody's.
	BotRounds int
	// The lowest inaccuracy seen per weapon definition, merged with the floors passed in. See
	// shots.go: the caller keeps these across demos.
	Floors map[uint32]float64
}
