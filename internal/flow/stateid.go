package flow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
)

// stateIDBytes is the number of bytes of the id of a state folder. The id is twice as many hex digits.
const stateIDBytes = 6

// stateIDContext is the context key of the state id of a run.
type stateIDContext struct{}

// stateIDOf names the state folder dir of this machine, to keep the host jobs and review checkouts of two state folders apart.
func stateIDOf(dir string) string {
	machine, _ := os.Hostname() //nolint:errcheck // with no host name the path alone tells the folders of one machine apart
	sum := sha256.Sum256([]byte(machine + "\x00" + dir))

	return hex.EncodeToString(sum[:stateIDBytes])
}

// withStateID returns the context of a workflow with the state id that its input records.
func withStateID(ctx dbos.Context, id string) dbos.Context { //nolint:ireturn // the context of a run is the interface of the workflow library
	return dbos.WithValue(ctx, stateIDContext{}, id)
}

// stateID returns the state id that withStateID put in ctx, or an empty text when it holds none.
func stateID(ctx context.Context) string {
	// A context value is untyped, and a context with no id gives nil, which reads as the empty id.
	id, _ := ctx.Value(stateIDContext{}).(string) //nolint:errcheck // see above

	return id
}
