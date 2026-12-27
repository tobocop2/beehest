package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/sandbox/gaterun"
)

// forkingStep is a step that ignores TERM and starts a process each 10 ms. Each process has the file on its command line and ends by itself after 30 seconds.
func forkingStep(file string) string {
	return `perl -e '$SIG{TERM} = "IGNORE"; for (1 .. 1500) { if (!fork) { sleep 30; exit } select undef, undef, undef, 0.01 }' ` + model.ShellQuote(file)
}

// timedStepGate returns the gate of a project with a gate_program and the sandbox off, as the engine builds it, and its request. The first step makes the file
// ready and the second one is a forkingStep with a timeout. Only a project with a gate_program puts a step under `timeout` on this machine.
func timedStepGate(t *testing.T, repo, head, ready, file string) (gate.Gate, gate.Request) {
	t.Helper()

	projects := programGateProject("", []string{"scripts/"})
	found := projects["p"]
	found.Sandbox, found.Gate, found.Host = model.SandboxOff, "", &model.HostConfig{Local: true}
	found.GateSteps = []model.GateSpec{
		{Name: "ready", Command: "echo x > " + model.ShellQuote(ready)},
		{Name: "slow", Command: forkingStep(file), Timeout: time.Minute},
	}
	projects["p"] = found

	tools, err := resolveGateTools(config.ProcessEnv()["PATH"])
	require.NoError(t, err)

	tree := func(context.Context, string) (gate.State, error) {
		return gate.State{Head: head, Tree: "tree", Clean: true}, nil
	}
	local := projectGate{
		projects: projects, sandbox: gaterun.Sandbox{Projects: projects}, tools: tools, timeout: time.Minute,
		programs: program.Programs{Local: program.LocalRunner(nil, gitexec.Repositories{})},
	}

	return gate.New(local.shellFor("p"), tree, nil).WithProgramShell(local.programShellFor("p")).WithTools(tools),
		gate.Request{Project: found.Project, Dir: repo, BaseSHA: head}
}

// stepProcesses lists the ids of the live processes that have the file on their command line.
func stepProcesses(t *testing.T, file string) []int {
	t.Helper()

	out, err := exec.CommandContext(context.Background(), "ps", "-axww", "-o", "pid=,stat=,command=").Output()
	require.NoError(t, err)

	var ids []int

	for line := range strings.Lines(string(out)) {
		if words := strings.Fields(line); strings.Contains(line, file) && !strings.HasPrefix(words[1], "Z") {
			id, err := strconv.Atoi(words[0])
			require.NoError(t, err)

			ids = append(ids, id)
		}
	}

	return ids
}

// cancelAfter calls cancel the given time after the file ready appears.
func cancelAfter(ctx context.Context, cancel func(), ready string, after time.Duration) {
	for _, err := os.Stat(ready); err != nil && ctx.Err() == nil; _, err = os.Stat(ready) {
		time.Sleep(time.Millisecond)
	}

	time.Sleep(after)
	cancel()
}

// A canceled gate ends its timed step at each moment: before the step runs, while it starts, and while it starts processes of its own.
func TestProjectGate_ACanceledGateEndsItsTimedStepAtEachMoment(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"perl", "timeout"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("the test needs %s: %v", name, err)
		}
	}

	repo := repoWithCommit(t)
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "scripts"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "scripts", "check.sh"), []byte("exit 0\n"), 0o600))
	runGit(t, repo, "add", "scripts")
	runGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "base")

	head := gitHead(t, repo, "main")

	for run := range 48 {
		// The first runs cancel the gate in the first instant of the step, and the last ones after about a second.
		after := time.Duration(run*run/2) * time.Millisecond

		t.Run(fmt.Sprintf("run %d after %s", run, after), func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			file, ready := filepath.Join(dir, "step"), filepath.Join(dir, "ready")
			t.Cleanup(func() {
				for _, pid := range stepProcesses(t, file) {
					_ = syscall.Kill(pid, syscall.SIGKILL) //nolint:errcheck // what a failed test leaves
				}
			})

			g, request := timedStepGate(t, repo, head, ready, file)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			go cancelAfter(ctx, cancel, ready, after)

			_, err := g.Run(ctx, request)
			require.ErrorIs(t, err, context.Canceled)
			require.FileExists(t, ready)

			time.Sleep(300 * time.Millisecond)
			assert.Empty(t, stepProcesses(t, file), "a process of the step outlives its gate")
		})
	}
}
