// Package fixcap decides whether an item has used every fix round its limit allows.
package fixcap

// Exhausted reports whether the item has used every fix round that the limit allows.
func Exhausted(used, limit int) bool {
	return used >= limit
}

// NextRound returns the number of the next fix round and whether the item may run it.
func NextRound(used, limit int) (int, bool) {
	return used + 1, !Exhausted(used, limit)
}
