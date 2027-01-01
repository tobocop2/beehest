package proctest_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/proc/proctest"
)

func TestStandingScopes_NamesTheGroupOfEachUnitAndNoneOfTheCommand(t *testing.T) { //nolint:tparallel // the check after the subtest needs the end of it
	t.Parallel()

	dir := t.TempDir()
	// The unit names a folder of the cgroup tree of the user, so each test process has its own.
	unit := fmt.Sprintf("beehest-proctest-%d", os.Getpid())

	t.Run("call", func(t *testing.T) {
		text := proctest.StandingScopes(t, dir)
		call := exec.CommandContext(t.Context(), "sh", "-c", text, "sh", "--user", "--unit="+unit, "--", "tool", "--unit=other") //nolint:gosec // the text of the test

		out, err := call.CombinedOutput()

		require.NoError(t, err, string(out))

		made, err := os.ReadFile(filepath.Join(dir, "groups")) //nolint:gosec // a path inside the test folder
		require.NoError(t, err)
		assert.Regexp(t, `^/sys/fs/cgroup/user\.slice/.*/`+unit+`\.scope\n$`, string(made))
	})

	made, err := os.ReadFile(filepath.Join(dir, "groups")) //nolint:gosec // a path inside the test folder
	require.NoError(t, err)
	assert.NoDirExists(t, string(made[:len(made)-1]), "the group goes at the end of its test")
}
