package gitlab_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
)

const projectRead = "projects/group%2Fsub%2Fproject"

func TestProbe_StatusesAreMissingWhenTheChecksRouteIsNotFound(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{"default_branch":"main"}`, projectRead)
	run.fail("glab: 404 Not Found", "external_status_checks")

	err := newForge(t, run).Probe(t.Context(), forge.AbilityStatuses)
	require.ErrorIs(t, err, forge.ErrNoCapability)
}

func TestProbe_StatusesWorkWhenTheChecksRouteAnswers(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{"default_branch":"main"}`, projectRead)
	run.on(`[]`, "external_status_checks")

	require.NoError(t, newForge(t, run).Probe(t.Context(), forge.AbilityStatuses))
}

func TestProbe_AFailedReadOfTheChecksIsNotAMissingAbility(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{"default_branch":"main"}`, projectRead)
	run.fail("glab: 500 Server Error", "external_status_checks")

	err := newForge(t, run).Probe(t.Context(), forge.AbilityStatuses)
	require.Error(t, err)
	assert.NotErrorIs(t, err, forge.ErrNoCapability)
}

func TestProbe_AnAbilityThatNeedsNoProbeIsAccepted(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	require.NoError(t, newForge(t, run).Probe(t.Context(), forge.AbilityOpener))
	assert.Empty(t, run.Calls)
}
