package flow

import (
	"cmp"
	"crypto/rand"
	"fmt"
	"strconv"
	"strings"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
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

// forkKey names the take of the claim by a fork into the run with this id from the state folder dir. A fork that stopped after its take made no run, so the next fork of the same run from the same folder gets the same id and the same key, and takes that claim again.
func (in ItemInput) forkKey(run, dir string) string {
	return strings.Join([]string{cmp.Or(in.ClaimKey, rand.Text()), "fork", stateIDOf(dir), run}, "/")
}

// resumeKey names the take of the claim by a resume of the run in row from the state folder dir. The same resume gets the same key again until the run goes on, because the key holds the end of the run.
// The id of the last cancel of the run is a part of the key, so no give-back of a cancel, also a late or a second one, releases the claim of a later resume.
func (in ItemInput) resumeKey(row dbos.WorkflowStatus, dir string) (string, error) {
	var canceled string
	if _, err := decodeAttribute(row, cancelIDAttribute, &canceled); err != nil {
		return "", fmt.Errorf("read the id of the last cancel of run %s: %w", row.ID, err)
	}

	end := strconv.FormatInt(row.CompletedAt.UnixMilli(), 10)

	return strings.Join([]string{cmp.Or(in.ClaimKey, rand.Text()), end, canceled, stateIDOf(dir), row.ID}, "/"), nil
}
