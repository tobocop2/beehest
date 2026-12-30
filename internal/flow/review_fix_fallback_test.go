package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReviewFix_EachStepOfTheLoopRunsOnItsFallbackWhileItsRunnerIsSpent(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, alwaysChanges, noFindings, sameMechanism, `{"decision":"replace","reason":"the framework already retries"}`)
	rig.h.writer = newFakeWriter()

	steps, spent := map[string]any{}, map[string]bool{}
	for _, step := range []string{"plan", "implement", "review", "fix", "design"} {
		spent["r-"+step] = true
		steps[step] = map[string]any{
			"runner": "r-" + step, "family": "family-" + step,
			"fallback": map[string]any{"model": "free-model", "runner": "free-" + step, "family": "free-" + step, "free": true},
		}
	}

	rig.h.picker = spentOwnRunners{fakeLogins: fakeLogins{login: testLogin}, names: spent}
	rig.setRound("steps", steps)

	_, err := runPipeline(rig.h.engine(t), file)
	require.NoError(t, err)

	assert.Equal(t, []string{
		"free-plan", "free-implement", "free-implement", "free-review", "free-fix",
		"free-review", "free-fix", "free-review", "free-review", "free-design",
	}, requestLogins(rig.h.agents.seen()))
}
