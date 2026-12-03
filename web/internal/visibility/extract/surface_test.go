package extract

import "testing"

// Tokens as stored in de_dust2's m_surfacePropertyHashes (CS2 1.42.0.1).
func TestStringToken(t *testing.T) {
	for name, want := range map[string]uint32{"concrete": 436732118, "glass": 1432157305, "Wood_Dense": 665398398} {
		if got := stringToken(name); got != want {
			t.Errorf("stringToken(%q) = %d, want %d", name, got, want)
		}
	}
}
