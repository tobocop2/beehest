package host_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

func TestEnsureUnused_ReportsAUserThatItFoundBeforeTheProcessesThatItCannotRead(t *testing.T) {
	t.Parallel()

	sh := &proctest.Scripted{}
	sh.PlanResult(model.CommandResult{Stdout: "/proc/412/cwd\n", Stderr: "find: /proc/1/fd: Permission denied", ExitCode: 1}, "-c")

	err := host.EnsureUnused(t.Context(), sh, "/home/lane1")

	require.ErrorIs(t, err, host.ErrInUse)
	require.NotErrorIs(t, err, host.ErrInUseRead)
}
