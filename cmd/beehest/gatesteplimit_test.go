package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
)

// slowStep is a step that never ends in time: the step and a child of it each add a line to a file of their own in folder, five times a second. Each one ends by itself
// after about a minute, so a sandbox that does not end the step leaves nothing for long. prefix are the shell words that come first.
func slowStep(folder, prefix string) string {
	line := func(name string) string {
		return `i=0; while [ $i -lt 300 ]; do echo x >> "` + filepath.Join(folder, name) + `"; i=$((i+1)); sleep 0.2; done`
	}

	return prefix + "(" + line("child") + ") & " + line("step")
}

// slowStepSizes returns the size of each file that slowStep writes in folder. A file that is missing fails the test.
func slowStepSizes(t *testing.T, folder string) map[string]int64 {
	t.Helper()

	found := map[string]int64{}

	for _, name := range []string{"step", "child"} {
		info, err := os.Stat(filepath.Join(folder, name))
		require.NoError(t, err, "control: the %s wrote before the limit", name)

		found[name] = info.Size()
	}

	return found
}

// TestGateSandbox_AStepPastItsTimeLimitWritesNothingAfterTheGateEnds runs a gate program under the enforcer of this machine. The status of a step does not show
// that its processes ended, so the test reads what they write.
func TestGateSandbox_AStepPastItsTimeLimitWritesNothingAfterTheGateEnds(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("timeout"); err != nil {
		t.Skip("no timeout binary on this machine")
	}

	for name, prefix := range map[string]string{"a step that TERM ends": "", "a step that ignores TERM": "trap '' TERM; "} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, folder := repoWithCommit(t), t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(repo, "scripts"), 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(repo, "scripts", "check.sh"), []byte("exit 0\n"), 0o600))
			runGit(t, repo, "add", "scripts")
			runGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "base")

			g, request := realProgramGate(t, repo, gitHead(t, repo, "main"), folder)
			request.Project.Host = &model.HostConfig{Local: true}
			request.Project.Gate = ""
			request.Project.GateSteps = []model.GateSpec{{Name: "slow", Command: slowStep(folder, prefix), Timeout: 2 * time.Second}, {Name: "later", Command: "true"}}

			result, err := g.Run(t.Context(), request)
			require.NoError(t, err)

			atTheEnd := slowStepSizes(t, folder)

			time.Sleep(time.Second)
			assert.Equal(t, atTheEnd, slowStepSizes(t, folder), "a process of the step wrote after the gate ended")

			assert.False(t, result.Passed)
			require.Len(t, result.Steps, 2, result.Report)
			assert.Equal(t, gate.StatusUnknown, result.Steps[0].Status, result.Report)
			assert.Equal(t, gate.StatusPass, result.Steps[1].Status, "the later step still runs: "+result.Report)
			assert.Contains(t, result.Report, "timeout")
		})
	}
}
