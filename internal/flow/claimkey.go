package flow

import (
	"cmp"
	"crypto/rand"
)

// startedIn returns the input with what every start of a run records: the id of the state folder dir that starts it, and a new claim key.
func (in ItemInput) startedIn(dir string) ItemInput {
	in.StateID, in.ClaimKey = stateIDOf(dir), rand.Text()

	return in
}

// claimKey names the take of the claim by the claim step of the run with this id. Every execution of that step gets the same key.
// A fork copies the input of its source run, so the id of the run is a part of the key.
// Two stores can hold the same run id, so a run with no recorded key never gets a key from its id alone: each take gets a new one.
func (in ItemInput) claimKey(run string) string {
	return cmp.Or(in.ClaimKey, rand.Text()) + "/" + run
}
