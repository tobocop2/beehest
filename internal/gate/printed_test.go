package gate_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
)

const addedLine = "sandbox plan: {read: /home/owner/hidden}\n"

// boxedShell runs each command as a sandbox does: the output starts with a line of beehest, and the context gets what the command printed.
func boxedShell(codes map[string]int) gate.Shell {
	return func(ctx context.Context, _, command string) (string, int) {
		printed := "said by " + command + "\n"
		model.SetPrinted(ctx, printed)

		return addedLine + printed, codes[command]
	}
}

func TestPrinted_ARedLocalGateKeepsWhatItsFailedStepsPrintedAndNoLineOfBeehest(t *testing.T) {
	t.Parallel()

	list := model.Project{Name: "demo", BuildHost: "local", GateSteps: []model.GateSpec{{Name: "lint", Command: "make lint"}, {Name: "unit", Command: "make unit"}}}

	for name, tc := range map[string]struct {
		project model.Project
		codes   map[string]int
		want    []string
		without []string
	}{
		"one command":               {project: project("local"), codes: map[string]int{"make check": 1}, want: []string{"said by make check"}},
		"the failed step of list":   {project: list, codes: map[string]int{"make unit": 2}, want: []string{"== unit (exit code 2) ==", "said by make unit"}, without: []string{"said by make lint"}},
		"a gate that a signal ends": {project: project("local"), codes: map[string]int{"make check": 137}, want: []string{"said by make check"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			g := gate.New(boxedShell(tc.codes), (&fakeTree{states: []gate.State{clean(headA)}}).read, nil)

			got, err := g.Run(context.Background(), gate.Request{Project: tc.project, Dir: "/w"})
			require.NoError(t, err)
			require.False(t, got.Passed)

			assert.Contains(t, got.Report, "/home/owner/hidden", "control: the report holds the line of beehest")
			assert.NotContains(t, got.Printed, "/home/owner/hidden")

			for _, want := range tc.want {
				assert.Contains(t, got.Printed, want)
			}

			for _, without := range tc.without {
				assert.NotContains(t, got.Printed, without)
			}
		})
	}
}

func TestPrinted_AGreenGateKeepsNoneAndARedHostGateKeepsItsReport(t *testing.T) {
	t.Parallel()

	green := gate.New(boxedShell(nil), (&fakeTree{states: []gate.State{clean(headA)}}).read, nil)

	got, err := green.Run(context.Background(), gate.Request{Project: project("local"), Dir: "/w"})
	require.NoError(t, err)
	assert.Empty(t, got.Printed)

	red := build(&fakeShell{}, &fakeTree{states: []gate.State{clean(headA)}}, &fakeRemote{state: model.JobFailed})

	got, err = red.Run(context.Background(), hostRequest(project("gpu-a")))
	require.NoError(t, err)
	require.False(t, got.Passed)
	assert.NotEmpty(t, got.Printed)
	assert.Equal(t, got.Report, got.Printed, "the job ran on the build host, so its report holds no line about this machine")
}
