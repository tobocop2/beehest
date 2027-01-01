package gate_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
)

// lintLine is the line of the failed step that a fix agent needs.
const lintLine = "store.go:12:2: unused variable x"

// noisy is an output that is longer than every limit of a report.
var noisy = strings.Repeat("ok  a package that passed\n", 2000)

// listShell answers each command of a gate list with its own output and code.
type listShell map[string]struct {
	output string
	code   int
}

func (l listShell) run(_ context.Context, _, command string) (string, int) {
	return l[command].output, l[command].code
}

// localListReport is the report of a local gate list whose first step fails and whose last step prints more than the limit.
func localListReport(t *testing.T, lintOutput string) gate.Result {
	t.Helper()

	shell := listShell{"make fmt": {}, "make lint": {output: lintOutput, code: 2}, "make test": {output: noisy}}
	g := gate.New(shell.run, (&fakeTree{states: []gate.State{clean(headA)}}).read, func(model.Project) (gate.Remote, error) { return &fakeRemote{}, nil })

	result, err := g.Run(context.Background(), gate.Request{Project: listProject("local"), Dir: "/w"})
	require.NoError(t, err)
	require.False(t, result.Passed)

	return result
}

func TestReport_ARedLocalListHoldsTheLinesOfTheFailedStepBeforeALongLaterStep(t *testing.T) {
	t.Parallel()

	result := localListReport(t, lintLine+"\n")

	assert.Contains(t, result.Report, lintLine)
	assert.Contains(t, result.Report, "== lint (exit code 2) ==")
	assert.NotContains(t, result.Report, "a package that passed", "the output of a step that passed is no reason of the red gate")
	assert.NotContains(t, result.Report, "is cut", "nothing of the step is cut")
}

func TestReport_TheFailedStepsOfALocalListShareTheRoomOfTheWholeReport(t *testing.T) {
	t.Parallel()

	long := func(bytes int) string { return lintLine + "\n" + strings.Repeat("x", bytes) + "\n" }

	for name, shell := range map[string]listShell{
		"only the last step fails":            {"make fmt": {}, "make lint": {}, "make test": {output: long(8300), code: 1}},
		"a short failed step leaves its room": {"make fmt": {output: "badly formatted\n", code: 1}, "make lint": {}, "make test": {output: long(14000), code: 1}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			g := gate.New(shell.run, (&fakeTree{states: []gate.State{clean(headA)}}).read, func(model.Project) (gate.Remote, error) { return &fakeRemote{}, nil })

			result, err := g.Run(context.Background(), gate.Request{Project: listProject("local"), Dir: "/w"})
			require.NoError(t, err)

			assert.Contains(t, result.Report, lintLine, "the cause at the start of the step is there, as it was in the end of the whole output")
			assert.NotContains(t, result.Report, "is cut")
			assert.LessOrEqual(t, len(result.Report), 16*1024)
		})
	}
}

func TestReport_AGreenLocalListKeepsTheLastBytesOfItsOutput(t *testing.T) {
	t.Parallel()

	shell := listShell{"make fmt": {output: lintLine}, "make lint": {}, "make test": {output: noisy + "THE-END"}}
	g := gate.New(shell.run, (&fakeTree{states: []gate.State{clean(headA)}}).read, func(model.Project) (gate.Remote, error) { return &fakeRemote{}, nil })

	result, err := g.Run(context.Background(), gate.Request{Project: listProject("local"), Dir: "/w"})
	require.NoError(t, err)

	assert.True(t, result.Passed)
	assert.Contains(t, result.Report, "THE-END")
	assert.NotContains(t, result.Report, lintLine, "the start of the output is over the limit")
	assert.LessOrEqual(t, len(result.Report), 16*1024)
}

func TestReport_ALocalStepWithMoreOutputThanTheLimitSaysThatItIsCut(t *testing.T) {
	t.Parallel()

	result := localListReport(t, noisy+lintLine+"\n")

	assert.Contains(t, result.Report, lintLine, "the report keeps the end of the step")
	assert.Contains(t, result.Report, "The start of this output is cut.")
	assert.Less(t, len(result.Report), 16*1024)
}

func TestReport_ARedHostListHoldsTheLinesOfEachFailedStepAndNamesACut(t *testing.T) {
	t.Parallel()

	log := strings.Join([]string{"beehest-gate-outputs", "", "", "beehest-gate-step fmt rc=0", "", "the rest of a cut line", lintLine, "beehest-gate-step lint rc=2 cut", "", "ok", "beehest-gate-step test rc=1", ""}, "\n")

	result := hostListResult(t, model.JobFailed, log, nil)

	assert.Equal(t, []gate.Step{step("fmt", gate.StatusPass), step("lint", gate.StatusFail), step("test", gate.StatusFail)}, brief(result.Steps))
	assert.Contains(t, result.Report, "== lint (exit code 2) ==\nThe start of this output is cut.")
	assert.Contains(t, result.Report, lintLine)
	assert.Contains(t, result.Report, "== test (exit code 1) ==\nok\n", "the output of the last step is whole")
}

func TestReport_AHostLogThatNamesNoFailedStepGivesItsEnd(t *testing.T) {
	t.Parallel()

	for name, log := range map[string]string{
		"no step line":     "checkout done\nno space left on device\n",
		"every step green": "beehest-gate-step fmt rc=0\nbeehest-gate-step lint rc=0\nbeehest-gate-step test rc=0\nno space left on device\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, hostListResult(t, model.JobFailed, log, nil).Report, "no space left on device")
		})
	}
}

func TestReport_AHostReportGivesNoOrderToReadALogAndStillSaysWhereTheLogIs(t *testing.T) {
	t.Parallel()

	for name, remote := range map[string]gate.Remote{
		"a host with no log": &fakeRemote{state: model.JobFailed},
		"a log with a step":  logRemote{fakeRemote: &fakeRemote{state: model.JobFailed}, log: "beehest-gate-step command rc=1\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			g := gate.New((&fakeShell{}).run, (&fakeTree{states: []gate.State{clean(headA)}}).read, func(model.Project) (gate.Remote, error) { return remote, nil })

			result, err := g.Run(context.Background(), hostRequest(project("gpu-a")))
			require.NoError(t, err)

			assert.NotContains(t, result.Report, "Read its log")
			assert.Contains(t, result.Report, "A person can read its full log on gpu-a.")
		})
	}
}

func TestReport_ALocalGateStringPastTheLimitSaysThatOnlyTheLastBytesAreKept(t *testing.T) {
	t.Parallel()

	g := build(&fakeShell{output: noisy + "THE-END", code: 1}, &fakeTree{states: []gate.State{clean(headA)}}, &fakeRemote{})

	result, err := g.Run(context.Background(), gate.Request{Project: project("local"), Dir: "/w"})
	require.NoError(t, err)

	assert.True(t, strings.HasPrefix(result.Report, "Only the last "), result.Report[:80])
	assert.True(t, strings.HasSuffix(result.Report, "THE-END"))
	assert.LessOrEqual(t, len(result.Report), 16*1024)
}
