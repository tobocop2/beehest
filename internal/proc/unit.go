package proc

import "crypto/rand"

// unitPrefix starts the name of every scope that this program makes.
const unitPrefix = "beehest-"

// NewUnit returns a scope name that no other call returns. The caller records it before it starts the scope, so a later start of beehest can stop it.
func NewUnit() string {
	return newUnit(unitPrefix)
}

// newUnit returns a unit name that no other call has: the scope of a name that exists fails to start.
func newUnit(prefix string) string {
	return prefix + rand.Text()
}
