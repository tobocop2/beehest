package flow

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// spentOwnRunners is a pool that picks as fakeLogins does and finds each runner of the names spent.
type spentOwnRunners struct {
	fakeLogins

	names map[string]bool
}

func (l spentOwnRunners) Standing(_ context.Context, _, login string) (Standing, error) {
	if l.names[login] {
		return Standing{State: StandingSpent}, nil
	}

	return Standing{State: StandingRoom}, nil
}

// spentLoopSteps name a runner of its own and a free fallback for the review step and for the fix step.
const spentLoopSteps = `{"implement": {"model": "sonnet"}, ` +
	`"review": {"model": "opus", "runner": "r-review", "fallback": {"model": "free-model", "runner": "free-review", "family": "free", "free": True}}, ` +
	`"fix": {"model": "sonnet", "runner": "r-fix", "fallback": {"model": "free-model", "runner": "free-fix", "free": True}}}`

func TestReviewFix_AStepOfTheLoopRunsOnItsFallbackWhileItsRunnerIsSpent(t *testing.T) {
	t.Parallel()

	rig := newUnmovedRig(t, unmovedCase{findings: oneFinding, fixes: []unmovedFix{{commits: true}}})
	rig.h.picker = spentOwnRunners{fakeLogins: fakeLogins{login: testLogin}, names: map[string]bool{"r-review": true, "r-fix": true}}

	flow, err := os.ReadFile(rig.file)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(rig.file, []byte(strings.Replace(string(flow), loopSteps, spentLoopSteps, 1)), 0o600)) //nolint:gosec // the file lies in the temp folder of this test

	_, err = runPipeline(rig.h.engine(t), rig.file)
	require.NoError(t, err)

	assert.Equal(t, []string{testLogin, "free-review", "free-fix", "free-review", "free-review"}, requestLogins(rig.h.agents.seen()))
}
