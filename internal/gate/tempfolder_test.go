package gate_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
)

func TestSteps_AFullTemporaryFolderGivesNoResultAndStopsTheGate(t *testing.T) {
	t.Parallel()

	var ran []string

	shell := func(_ context.Context, _, command string) (string, int) {
		ran = append(ran, command)

		return "no space left\n", model.ExitDiskFull
	}

	g := gate.New(shell, (&fakeTree{states: []gate.State{clean(headA)}}).read, nil)

	result, err := g.Run(context.Background(), gate.Request{Project: timeoutProject("local"), Dir: "/w"})

	require.NoError(t, err)
	assert.Equal(t, []string{"make build"}, ran)
	assert.Equal(t, []gate.Step{step("build", gate.StatusUnknown), step("test", gate.StatusUnknown)}, brief(result.Steps))
	assert.False(t, result.Passed)
	assert.Contains(t, result.Report, "no space left")
	assert.NotContains(t, result.Report, "signal")
}
