package cli_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// errDatabaseTaken is what the engine of these tests returns from Shutdown once it lost its database.
var errDatabaseTaken = errors.New("another engine took this database")

func TestServe_AnEngineThatLostItsDatabaseIsStoppedAndTheReasonIsTheError(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.runner.lost = make(chan struct{})
	rig.runner.shutdownErr = errDatabaseTaken
	close(rig.runner.lost)

	select {
	case got := <-startServe(t, rig):
		assert.Equal(t, 1, got.code)
		assert.Contains(t, got.stderr, errDatabaseTaken.Error())
	case <-time.After(serveWait):
		t.Fatal("serve goes on without its database")
	}

	assert.Equal(t, 1, rig.runner.count(), "Shutdown runs once")
}

func TestRun_AnEngineThatLostItsDatabaseEndsTheCommandWithTheReason(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.runner.block = make(chan struct{})
	rig.runner.lost = make(chan struct{})
	rig.runner.shutdownErr = errDatabaseTaken
	close(rig.runner.lost)

	code, _, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 1, code)
	assert.Contains(t, stderr, "stopped before the item finished")
	assert.Contains(t, stderr, errDatabaseTaken.Error())
}
