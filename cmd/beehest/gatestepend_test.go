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

// ignoreTERM is the perl statement of a step that does not stop on the first signal.
const ignoreTERM = `$SIG{TERM} = "IGNORE"; `

// forkingStep is a step that runs the perl statements first and then starts a process each 10 ms. Each process has the files on its command line and ends by
// itself after 30 seconds. With a second file, the step makes that file when some of its processes run.
func forkingStep(first string, files ...string) string {
	words := []string{`perl -e '` + first +
		`for (1 .. 1500) { if (!fork) { sleep 30; exit } if ($_ == 5 && @ARGV > 1) { open my $up, ">", $ARGV[1] } select undef, undef, undef, 0.01 }'`}
	for _, file := range files {
		words = append(words, model.ShellQuote(file))
	}

	return strings.Join(words, " ")
}

// timedStepGate returns the gate of a project with a gate_program, as the engine builds it, and its request. The sandbox of the project is off when box is
// nil. Only a project with a gate_program puts a step under `timeout` on this machine. A command of the gate may run for limit.
func timedStepGate(t *testing.T, repo, head string, box *gaterun.Sandbox, limit time.Duration, steps ...model.GateSpec) (gate.Gate, gate.Request) {
	t.Helper()

	projects := programGateProject("", []string{"scripts/"})
	found := projects["p"]
	found.Sandbox, found.Gate, found.Host, found.GateSteps = model.SandboxOff, "", &model.HostConfig{Local: true}, steps
	sandbox := gaterun.Sandbox{}

	if box != nil {
		sandbox, found.Sandbox, found.GateAllowWrite = *box, model.SandboxOn, box.Projects["p"].GateAllowWrite
	}

	projects["p"], sandbox.Projects = found, projects

	tools, err := resolveGateTools(config.ProcessEnv()["PATH"])
	require.NoError(t, err)

	tree := func(context.Context, string) (gate.State, error) {
		return gate.State{Head: head, Tree: "tree", Clean: true}, nil
	}
	local := projectGate{
		projects: projects, sandbox: sandbox, tools: tools, timeout: limit,
		programs: program.Programs{Local: program.LocalRunner(nil, gitexec.Repositories{}, nil)},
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

// stepRepository skips the test on a machine without the programs of a timed step, and returns a repository with a gate program and its head.
func stepRepository(t *testing.T) (string, string) {
	t.Helper()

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

	return repo, gitHead(t, repo, "main")
}

// stepFolder returns a new folder and the file in it that marks the processes of a step. The test ends what is left of them.
func stepFolder(t *testing.T) (string, string) {
	t.Helper()

	dir := t.TempDir()
	file := filepath.Join(dir, "step")
	t.Cleanup(func() {
		for _, pid := range stepProcesses(t, file) {
			_ = syscall.Kill(pid, syscall.SIGKILL) //nolint:errcheck // what a failed test leaves
		}
	})

	return dir, file
}

// cancelAfter calls cancel the given time after the file ready appears.
func cancelAfter(ctx context.Context, cancel func(), ready string, after time.Duration) {
	for _, err := os.Stat(ready); err != nil && ctx.Err() == nil; _, err = os.Stat(ready) {
		time.Sleep(time.Millisecond)
	}

	time.Sleep(after)
	cancel()
}

// cancelGate runs the gate and cancels it the given time after the file ready appears.
func cancelGate(t *testing.T, g gate.Gate, request gate.Request, ready string, after time.Duration) {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	go cancelAfter(ctx, cancel, ready, after)

	_, err := g.Run(ctx, request)
	require.ErrorIs(t, err, context.Canceled)
	require.FileExists(t, ready)
}

// assertNoStepProcess fails the test when a process of the step lives a moment after its gate ended.
func assertNoStepProcess(t *testing.T, file string) {
	t.Helper()

	time.Sleep(300 * time.Millisecond)
	assert.Empty(t, stepProcesses(t, file), "a process of the step outlives its gate")
}

// A canceled gate ends its timed step at each moment: before the step runs, while it starts, and while it starts processes of its own.
func TestProjectGate_ACanceledGateEndsItsTimedStepAtEachMoment(t *testing.T) {
	t.Parallel()

	repo, head := stepRepository(t)

	for run := range 48 {
		// The first runs cancel the gate in the first instant of the step, and the last ones after about a second.
		after := time.Duration(run*run/2) * time.Millisecond

		t.Run(fmt.Sprintf("run %d after %s", run, after), func(t *testing.T) {
			t.Parallel()

			dir, file := stepFolder(t)
			ready := filepath.Join(dir, "ready")
			g, request := timedStepGate(t, repo, head, nil, time.Minute,
				model.GateSpec{Name: "ready", Command: "echo x > " + model.ShellQuote(ready)},
				model.GateSpec{Name: "slow", Command: forkingStep(ignoreTERM, file), Timeout: time.Minute})

			cancelGate(t, g, request, ready, after)
			assertNoStepProcess(t, file)
		})
	}
}

// gateBuild builds the gate of one run, whose command may run for limit.
type gateBuild func(limit time.Duration) (gate.Gate, gate.Request)

// endByCancel cancels the gate while its step starts processes.
func endByCancel(t *testing.T, build gateBuild, ready string) {
	t.Helper()

	g, request := build(time.Minute)
	cancelGate(t, g, request, ready, 100*time.Millisecond)
}

// endByTimeLimit lets the time limit of the gate end it. A machine under load can need more than the limit to start the step, so the limit doubles until the
// step ran. The step starts processes for 15 seconds, which is longer than what the last limit leaves it.
func endByTimeLimit(t *testing.T, build gateBuild, ready string) {
	t.Helper()

	for limit := 2 * time.Second; limit <= 16*time.Second; limit *= 2 {
		g, request := build(limit)
		result, err := g.Run(t.Context(), request)
		require.NoError(t, err)

		if _, err := os.Stat(ready); err == nil {
			assert.False(t, result.Passed)
			assert.Contains(t, result.Report, "the gate command ran past its time limit", result.Report)

			return
		}
	}

	t.Fatal("the step did not run within the time limit of the gate")
}

// A gate that ends early, by a cancel or by its own time limit, leaves no process of its running timed step, in the sandbox and outside it.
func TestProjectGate_AGateThatEndsEarlyLeavesNoProcessOfItsTimedStep(t *testing.T) {
	t.Parallel()

	repo, head := stepRepository(t)
	ends := map[string]func(*testing.T, gateBuild, string){"a cancel": endByCancel, "the time limit of the gate": endByTimeLimit}
	steps := map[string]string{"a step that TERM ends": "", "a step that ignores TERM": ignoreTERM}

	for endName, end := range ends {
		for stepName, first := range steps {
			for place, sandboxed := range map[string]bool{"in the sandbox": true, "with no sandbox": false} {
				t.Run(endName+", "+stepName+", "+place, func(t *testing.T) {
					t.Parallel()

					dir, file := stepFolder(t)
					ready := filepath.Join(dir, "ready")

					var box *gaterun.Sandbox

					if sandboxed {
						enforced := realBox(t, repo, dir)
						box = &enforced
					}

					step := model.GateSpec{Name: "slow", Command: forkingStep(first, file, ready), Timeout: time.Minute}

					end(t, func(limit time.Duration) (gate.Gate, gate.Request) {
						return timedStepGate(t, repo, head, box, limit, step)
					}, ready)
					assertNoStepProcess(t, file)
				})
			}
		}
	}
}
