package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// A timed step of the job of a gate_program must not write after a cancel of the gate or after the time limit of the whole gate, in the sandbox and outside it.
func TestProjectGate_AGateThatEndsEarlyEndsItsTimedStep(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name    string
		sandbox model.SandboxMode
		// limit is the time limit of the whole gate. Zero is a cancel.
		limit time.Duration
	}{
		{"a_cancel_in_the_sandbox", model.SandboxOn, 0},
		{"the_time_limit_in_the_sandbox", model.SandboxOn, 8 * time.Second},
		{"a_cancel_with_the_sandbox_off", model.SandboxOff, 0},
		{"the_time_limit_with_the_sandbox_off", model.SandboxOff, 8 * time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			assertNoWriteAfterTheGate(t, c.sandbox, c.limit)
		})
	}
}

// assertNoWriteAfterTheGate runs a gate whose one timed step writes until something ends it, ends the gate early, and wants no write after that.
func assertNoWriteAfterTheGate(t *testing.T, mode model.SandboxMode, limit time.Duration) {
	t.Helper()

	repo := repoWithCommit(t)
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "scripts"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "scripts", "check.sh"), []byte("exit 0\n"), 0o600))
	runGit(t, repo, "add", "scripts")
	runGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "base")

	file := filepath.Join(t.TempDir(), "written")
	judge, project := earlyEndGate(t, repo, filepath.Dir(file), mode, limit)
	project.GateSteps = []model.GateSpec{{Name: "slow", Timeout: time.Minute, Command: "trap '' TERM; while :; do echo x >> " + model.ShellQuote(file) + "; sleep 0.05; done"}}
	request := gate.Request{Project: project, Dir: repo, BaseSHA: gitHead(t, repo, "main")}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	if limit == 0 {
		go cancelWhenWritten(ctx, cancel, file)
	}

	_, err := programGateOf(judge, gitHead(t, repo, "HEAD")).Run(ctx, request)
	if err != nil {
		require.ErrorIs(t, err, context.Canceled)
	}

	before, err := os.ReadFile(file) //nolint:gosec // the file that the step of this test writes
	require.NoError(t, err, "the step did not start")
	time.Sleep(700 * time.Millisecond)

	after, err := os.ReadFile(file) //nolint:gosec // the same file
	require.NoError(t, err)
	assert.Len(t, after, len(before), "a process of the step wrote after the gate ended")
}

// programGateOf is the gate that judges the head with the job of a gate_program that judge runs.
func programGateOf(judge projectGate, head string) gate.Gate {
	tree := func(context.Context, string) (gate.State, error) {
		return gate.State{Head: head, Tree: "tree", Clean: true}, nil
	}
	shell := func(context.Context, string, string) (string, int) { return "the shell of the project gate ran", 1 }

	return gate.New(shell, tree, nil).WithProgramShell(judge.programShellFor("p")).WithTools(judge.tools)
}

// earlyEndGate returns the gate of the project of repo, with the sandbox in the mode, whose job may write the folder shared, and the project of its request.
func earlyEndGate(t *testing.T, repo, shared string, mode model.SandboxMode, limit time.Duration) (projectGate, model.Project) {
	t.Helper()

	judge := projectGate{timeout: limit, projects: programGateProject("", []string{"scripts/"}), programs: program.Programs{Local: func(_, binary, dir string, maxRun time.Duration) proc.Runner {
		return proc.ExecRunner{Binary: binary, Dir: dir, Timeout: maxRun}
	}}}

	if mode == model.SandboxOn {
		judge.sandbox = realProgramBox(t, repo, shared)
		judge.projects = judge.sandbox.Projects
	}

	found := judge.projects["p"]
	// A project that builds here holds no block of a remote host, so no `timeout` of a run limit stands around its steps.
	found.Sandbox, found.Gate, found.Host = mode, "", nil
	judge.projects["p"] = found

	tools, err := resolveGateTools(config.ProcessEnv()["PATH"])
	require.NoError(t, err)

	judge.tools = tools

	return judge, found.Project
}

// cancelWhenWritten cancels the gate when the file exists.
func cancelWhenWritten(ctx context.Context, cancel context.CancelFunc, file string) {
	for ctx.Err() == nil {
		if _, err := os.Stat(file); err == nil {
			cancel()
		}

		time.Sleep(20 * time.Millisecond)
	}
}
