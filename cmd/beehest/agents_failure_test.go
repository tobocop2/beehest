package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/opencode"
)

// serverErrorLine is the error line that OpenCode 2.x prints when the server of a run exits before it listens.
const serverErrorLine = `{"type":"error","timestamp":1,"sessionID":"","error":{"type":"unknown","message":"Failed to start server on port 4101"}}`

func TestDescribe_ARunThatExitedNonZeroCarriesTheErrorLineOfTheCLIAsItsNote(t *testing.T) {
	t.Parallel()

	tap := newSessionTap(opencode.New(), agent.DefaultPrices(), nil)
	_, err := tap.Write([]byte(serverErrorLine + "\n"))
	require.NoError(t, err)

	got, err := describe(opencode.New(), t.TempDir(), t.TempDir(), tap, agent.Result{Outcome: agent.OutcomeExited, ExitCode: 1, Note: "the note of the runner"})
	require.NoError(t, err)
	assert.Equal(t, 1, got.ExitCode)
	assert.Equal(t, "the note of the runner; Failed to start server on port 4101", got.Note, "the error line of the CLI follows the note of the runner")

	notStarted := agent.Result{Outcome: agent.OutcomeNotStarted, Note: "the sandbox cannot be made"}
	got, err = describe(opencode.New(), t.TempDir(), t.TempDir(), tap, notStarted)
	require.NoError(t, err)
	assert.Equal(t, notStarted, got, "a run that did not start keeps its own note: the CLI printed nothing of it")
}
