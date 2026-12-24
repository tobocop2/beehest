package cli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRun_ARefusedStartOpensNoEngine(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.pinned = "/work/flow.star"
	rig.steering.openID = "item-12-r1"
	rig.steering.startRefusal = errFake

	code, _, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 1, code)
	assert.Contains(t, stderr, errFake.Error())
	assert.Zero(t, rig.engines, "the launch of an engine would recover the other items")
	assert.True(t, rig.steering.closeOK)
	require.Len(t, rig.steering.checked, 1)
	assert.Contains(t, rig.steering.checked[0], "item-12-r1", "the check is for the start that the command makes")
}
