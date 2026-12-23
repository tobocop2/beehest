package cli_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

const passItem = "round/integration/r2"

func TestRun_ARoundItemWithAnOpenPassContinuesItWithItsPinnedFileAndStoredMode(t *testing.T) {
	rig := newRig(t)
	rig.useFile = false
	rig.steering.pinned = "/work/flow.star"
	rig.steering.openPass = true
	rig.steering.openMode = model.SandboxOff
	t.Chdir(t.TempDir())

	code, stdout, stderr := rig.execute(t.Context(), "run", passItem)

	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "item "+passItem+" continues its open run with its pinned file /work/flow.star")
	assert.Contains(t, stderr, model.SandboxOffLine, "the line comes from the stored mode of the pass")
	assert.Equal(t, []string{passItem + "@p /work/flow.star"}, rig.runner.files)
}

func TestRun_AReplaceOfARoundItemWithAnOpenPassSaysThatItContinuesThePass(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.pinned = "/work/flow.star"
	rig.steering.openPass = true

	code, stdout, stderr := rig.execute(t.Context(), "run", passItem, "--on-open", "replace")

	require.Equal(t, 0, code, stderr)
	assert.True(t, strings.Contains(stdout, "continues its open run"), stdout)
	assert.NotContains(t, stdout, "replaces its open run", "a replace does not end a pass, so the start joins it")
}

func TestRun_AReplaceOfAnItemWithAnOpenRunThatIsNoPassStillSaysItReplaces(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.pinned = "/work/flow.star"

	code, stdout, stderr := rig.execute(t.Context(), "run", "12", "--on-open", "replace")

	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "item 12 replaces its open run, which pinned /work/flow.star")
}
