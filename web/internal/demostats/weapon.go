package demostats

// Weapon is the class of gun a shot or a hit came from, which is all the stats need to know.
type Weapon struct {
	Def   uint32 // item definition index, items_game.txt
	Class WeaponClass
}

type WeaponClass uint8

const (
	ClassOther WeaponClass = iota
	ClassPistol
	ClassSMG
	ClassRifle
	ClassSniper
	ClassShotgun
	ClassMG
	ClassKnife
	ClassGrenade // HE, molotov, incendiary: what utility damage is made of
)

// Automatic weapons are the ones a spray is measured on.
func (w Weapon) Automatic() bool {
	switch w.Class {
	case ClassSMG, ClassRifle, ClassMG:
		return true
	case ClassPistol:
		return w.Def == defCZ75
	}
	return false
}

// Gun is anything that fires a TEFireBullets: counted for accuracy and counter-strafing.
func (w Weapon) Gun() bool {
	switch w.Class {
	case ClassPistol, ClassSMG, ClassRifle, ClassSniper, ClassShotgun, ClassMG:
		return true
	}
	return false
}

// [SOURCE: demoinfocs-golang v5.3.0 common.EquipmentIndexMapping, read 2026-12-03]
const defCZ75 = 63
