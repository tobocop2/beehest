package agent

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox"
)

func TestRunConfined_HoldsNoMoreThanTheOutputLimitOfEachStream(t *testing.T) {
	t.Parallel()

	long := "head -c " + strconv.Itoa(model.OutputLimit+1) + " /dev/zero"
	run := func(script string) (string, string, error) {
		return runConfined(t.Context(), confinement{enforcer: &planEnforcer{}, plan: sandbox.Plan{}}, t.TempDir(), []string{"/bin/sh", "-c", script}, []string{"PATH=/usr/bin:/bin"})
	}

	out, _, err := run(long)
	require.ErrorIs(t, err, errOutputTooLong)
	assert.Len(t, out, model.OutputLimit)

	out, errs, err := run("printf ok; " + long + " >&2")
	require.NoError(t, err)
	assert.Equal(t, "ok", out)
	assert.Len(t, errs, model.OutputLimit)

	_, _, err = run(long + "; exit 3")
	require.ErrorContains(t, err, "exit status 3")
}
