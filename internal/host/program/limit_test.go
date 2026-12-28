package program

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// printing is a program that prints one byte more than beehest holds, and then ends with exit code 1.
func printing() []string {
	return []string{"/bin/sh", "-c", "head -c " + strconv.Itoa(model.OutputLimit+1) + " /dev/zero; exit 1"}
}

func TestRun_ACommandWhoseOutputIsTooLongStopsWithATextThatNamesTheRemedy(t *testing.T) {
	t.Parallel()

	runs := Programs{Trees: treeAt(t.TempDir()), Exec: realExec}

	got, err := runs.Run(t.Context(), Request{Project: "p", Item: "1", Run: printing(), Env: []string{"PATH=/usr/bin:/bin"}})

	require.ErrorIs(t, err, ErrOutputTooLong)
	require.ErrorContains(t, err, "it printed more than 16 MiB. Write the output to a file, and print only what the workflow reads")
	assert.Empty(t, got.Stdout, "no cut value reaches the workflow")
}

func TestRun_AGateKeepsTheEndOfALongReportAndItsExitCode(t *testing.T) {
	t.Parallel()

	runs := Programs{Trees: treeAt(t.TempDir()), Exec: realExec, JobEnv: []string{"PATH=/usr/bin:/bin"}}

	got, err := runs.Run(t.Context(), Request{Project: "p", Item: "1", Run: printing(), Gate: true})

	require.NoError(t, err)
	assert.Equal(t, 1, got.RC)
	assert.True(t, strings.HasPrefix(got.Stdout, "[the start of the output is dropped"), got.Stdout[:min(len(got.Stdout), 80)])
}

func TestRun_ASandboxedCommandWhoseOutputIsTooLongStops(t *testing.T) {
	t.Parallel()

	fake := &fakeSandbox{code: model.ExitOutputTooLong}
	runs := Programs{Trees: treeAt("/tree"), Sandbox: fake.sandbox()}

	_, err := runs.Run(t.Context(), Request{Project: "p", Item: "1", Run: []string{"make"}, Sandbox: &model.Sandbox{}})

	require.ErrorIs(t, err, ErrOutputTooLong)
}

func TestShell_AGateOverTheLimitKeepsItsExitCodeAndTheEndOfItsOutput(t *testing.T) {
	t.Parallel()

	for _, code := range []int{0, 3} {
		command := "head -c " + strconv.Itoa(model.OutputLimit+1) + " /dev/zero; echo the end; exit " + strconv.Itoa(code)

		out, got := Programs{Local: localSh}.Shell(t.Context(), "p", t.TempDir(), command, time.Minute)

		assert.Equal(t, code, got, "the code of a gate is its verdict")
		assert.True(t, strings.HasPrefix(out, "[the start of the output is dropped"), out[:min(len(out), 80)])
		assert.True(t, strings.HasSuffix(out, "the end\n"))
		assert.Less(t, len(out), 2*model.ReportLimit)
	}
}

func TestRun_ACommandThatReachesItsTimeLimitAndTheSizeLimitSaysBoth(t *testing.T) {
	t.Parallel()

	runs := Programs{Trees: treeAt(t.TempDir()), Exec: realExec}
	command := []string{"/bin/sh", "-c", "head -c " + strconv.Itoa(model.OutputLimit+1) + " /dev/zero; exec sleep 60"}

	_, err := runs.Run(t.Context(), Request{Project: "p", Item: "1", Run: command, Env: []string{"PATH=/usr/bin:/bin"}, Timeout: 10 * time.Second})

	require.ErrorIs(t, err, ErrOutputTooLong)
	require.ErrorContains(t, err, "it timed out, and it printed more than 16 MiB")
}
