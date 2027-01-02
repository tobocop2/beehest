package gate_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
)

const setupLine = "Cloning into '/home/ob/clone/tree'...\n"

func TestPrinted_ARedHostGateKeepsWhatItsFailedStepsPrintedInTheLogOfTheJob(t *testing.T) {
	t.Parallel()

	list := model.Project{Name: "demo", BuildHost: "gpu-a", GateSteps: []model.GateSpec{{Name: "lint", Command: "make lint"}, {Name: "unit", Command: "make unit"}}}

	for name, tc := range map[string]struct {
		project model.Project
		log     string
		want    []string
		none    bool
	}{
		"one command": {
			project: project("gpu-a"),
			log:     setupLine + "beehest-gate-outputs\n\nFAIL: boom\nbeehest-gate-step command rc=1\n",
			want:    []string{"FAIL: boom"},
		},
		"the failed step of list": {
			project: list,
			log:     setupLine + "beehest-gate-outputs\n\nsaid by lint\nbeehest-gate-step lint rc=0\n\nsaid by unit\nbeehest-gate-step unit rc=2\n",
			want:    []string{"== unit (exit code 2) ==", "said by unit"},
		},
		"a log that is cut at its start": {
			project: project("gpu-a"),
			log:     model.CutNote + "the run\nFAIL: boom\nbeehest-gate-step command rc=1\n",
			want:    []string{"FAIL: boom"},
		},
		"a job of a gate program": {
			project: model.Project{Name: "demo", Gate: "make check", BuildHost: "gpu-a", GateProgram: []string{"scripts"}},
			log:     setupLine + "beehest-gate-outputs\n\nFAIL: boom\nbeehest-gate-step command rc=1\n",
			want:    []string{"FAIL: boom"},
		},
		"a log with no step":        {project: project("gpu-a"), log: setupLine + "fatal: the clone failed\n", none: true},
		"a head that is refused":    {project: project("gpu-a"), log: setupLine + "beehest-gate-program the head changes scripts\n", none: true},
		"a log that cannot be read": {project: project("gpu-a"), none: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var remote gate.Remote = &fakeRemote{state: model.JobFailed}
			if tc.log != "" {
				remote = logRemote{fakeRemote: &fakeRemote{state: model.JobFailed}, log: tc.log}
			}

			g := gate.New((&fakeShell{}).run, (&fakeTree{states: []gate.State{clean(headA)}}).read, func(model.Project) (gate.Remote, error) { return remote, nil })

			got, err := g.Run(context.Background(), hostRequest(tc.project))
			require.NoError(t, err)
			require.False(t, got.Passed)

			if tc.none {
				assert.Empty(t, got.Printed)

				return
			}

			for _, want := range tc.want {
				assert.Contains(t, got.Printed, want)
			}

			for _, line := range []string{"/home/ob", "the gate job failed", "said by lint", "beehest-gate-"} {
				assert.NotContains(t, got.Printed, line)
			}
		})
	}
}
