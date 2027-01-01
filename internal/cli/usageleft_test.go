package cli_test

import (
	"context"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// leavingRead is a usage read whose kill at its end cannot prove the end of its processes, because ps fails.
func leavingRead(t *testing.T) func(context.Context, model.Runner) model.Reading {
	t.Helper()

	ps := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(ps, "ps"), "#!/bin/sh\nexit 1\n"))

	return func(ctx context.Context, _ model.Runner) model.Reading {
		cmd := proc.GroupCommand(ctx, "/bin/sleep", []string{"30"}, ps)
		assert.NoError(t, cmd.Start())

		t.Setenv("PATH", ps)
		assert.NoError(t, proc.KillGroupNoted(ctx, cmd))
		assert.Error(t, cmd.Wait(), "the program ended by a signal")

		return model.Known(model.Usage{})
	}
}

// A usage read with no engine has no log, so the command says on the terminal which processes the read left.
func TestDoctor_AUsageReadThatLeavesProcessesWarnsAndNamesThem(t *testing.T) { //nolint:paralleltest // the read changes PATH for the process
	m := newMachine(t)

	code, out := runDoctor(t, m, cli.Doctor{Logins: claudeLogin(leavingRead(t))}, m.env())

	require.Equal(t, 0, code, out)
	assert.Regexp(t, regexp.MustCompile(`(?m)^WARN processes may still run after a usage read: .*\d+`), out)
}

func TestRun_AUsageReadOfTheStartOfARoundThatLeavesProcessesWarnsAndNamesThem(t *testing.T) { //nolint:paralleltest // the read changes PATH for the process
	rig := newRig(t)
	writeConfig(t, rig.dir, "runners.star", validRunners)
	rig.logins = map[model.Agent]func(context.Context, model.Runner) model.Reading{"claude": leavingRead(t)}

	code, _, stderr := rig.execute(t.Context(), "run", "round/integration/s1")

	require.Equal(t, 0, code, stderr)
	assert.Regexp(t, regexp.MustCompile(`(?m)^warning: processes may still run after a usage read: .*\d+`), stderr)
}
