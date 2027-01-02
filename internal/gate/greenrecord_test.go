package gate

import (
	"context"
	"errors"
	"os/exec"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// dirShell runs the command of a local gate in a real shell in dir.
func dirShell(t *testing.T) Shell {
	t.Helper()

	return func(ctx context.Context, dir, command string) (string, int) {
		job := exec.CommandContext(ctx, "sh", "-c", command) //nolint:gosec // the command of the test
		job.Dir = dir

		out, err := job.CombinedOutput()

		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return string(out), exit.ExitCode()
		}

		require.NoError(t, err, string(out))

		return string(out), 0
	}
}

var blankLines = regexp.MustCompile(`\n+`)

// squeezed is text with no blank line and no line end at its end: a job log keeps no line end at the end of an output of a step.
func squeezed(text string) string {
	return regexp.MustCompile(`\n+$`).ReplaceAllString(blankLines.ReplaceAllString(text, "\n"), "")
}

func squeezedResult(result Result) Result {
	result.Report = squeezed(result.Report)

	steps := make([]Step, 0, len(result.Steps))
	for _, step := range result.Steps {
		step.Output = squeezed(step.Output)
		steps = append(steps, step)
	}

	result.Steps = steps

	return result
}

func TestRecord_AGreenGateOfABuildHostHoldsWhatALocalGateHolds(t *testing.T) {
	t.Parallel()

	counted := threeCases("r/unit.xml") + "; echo UNIT-OUT"

	for name, project := range map[string]model.Project{
		"a gate list": stepList(
			model.GateSpec{Name: "unit", Command: counted, Report: "r/unit.xml"},
			model.GateSpec{Name: "lint", Command: "echo LINT-OUT"},
		),
		"one command":                {Name: "demo", Gate: counted, TestReport: "r/unit.xml"},
		"one command with no report": {Name: "demo", Gate: "echo ONLY-OUT"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, head, tip := stepsRepo(t)
			log := stepsJob(t, project, repo, head, "main", tip)
			log = log[max(0, len(log)-logTailSize):]

			local, err := Gate{shell: dirShell(t)}.local(t.Context(), Request{Project: project, Dir: repo}, head)
			require.NoError(t, err)
			require.True(t, local.Passed)

			hosted := project
			hosted.BuildHost = "cluster"

			remote, err := wait(t.Context(), locatingRemote{Remote: succeeded{}, log: log, path: "/work/.beehest/7.log"}, hosted, "7", head)
			require.NoError(t, err)
			assert.Equal(t, "cluster", remote.Host)
			assert.Equal(t, "/work/.beehest/7.log", remote.Log)

			remote.Host, remote.Log = "", ""
			assert.Equal(t, squeezedResult(local), squeezedResult(remote))

			program, err := localVerdict(t.Context(), Request{Project: project}, head, log, 0)
			require.NoError(t, err)
			assert.Equal(t, squeezedResult(local), squeezedResult(program), "a green gate program on this machine reads the same log")
		})
	}
}

func TestRecord_AStopWhileTheLogOfAGreenGateIsReadKeepsTheJobForTheNextWait(t *testing.T) {
	t.Parallel()

	project := stepList(model.GateSpec{Name: "lint", Command: "true"})
	project.BuildHost = "cluster"
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := wait(ctx, locatingRemote{Remote: succeeded{}, logErr: context.Canceled}, project, "7", "abc")

	require.ErrorIs(t, err, context.Canceled)
}
