package gitlab_test

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFailedLog_ReadsTheTraceOfTheJobThatTheLinkNames(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on("step 1\nstep 2 failed\n", projectRead+"/jobs/42/trace")

	got, err := newForge(t, run).FailedLog(t.Context(), "https://gitlab.example.com/group/sub/project/-/jobs/42")
	require.NoError(t, err)
	require.Equal(t, "step 1\nstep 2 failed\n", got)
}

func TestFailedLog_ALinkWithNoJobIsRefusedBeforeGlabRuns(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}

	_, err := newForge(t, run).FailedLog(t.Context(), "https://gitlab.example.com/group/sub/project/-/pipelines")
	require.ErrorContains(t, err, "names no job")
	require.Empty(t, run.Calls)
}

func TestFailedLog_AFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.fail("glab: 404 Not Found", "/trace")

	_, err := newForge(t, run).FailedLog(t.Context(), "https://gitlab.example.com/group/sub/project/-/jobs/42")
	require.ErrorContains(t, err, "cannot read the log")
}
