package workdir_test

import (
	"flag"
	"io/fs"
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/exampletest/workdir"
)

//nolint:paralleltest // it sets a flag of the test binary
func TestEnter_TurnsOffTheRecordOfReadFiles(t *testing.T) {
	require.NoError(t, flag.Set("test.testlogfile", "record"))

	require.NoError(t, workdir.Enter("."))

	assert.Empty(t, flag.Lookup("test.testlogfile").Value.String())
}

//nolint:paralleltest // it sets a flag of the test binary
func TestEnter_RefusesAFolderThatIsNotThere(t *testing.T) {
	require.ErrorIs(t, workdir.Enter("no-such-folder"), fs.ErrNotExist)
}

// The second run of a package that keeps its record shows "(cached)".
func TestEnter_GoTestStoresNoResultOfAPackageThatUsesIt(t *testing.T) {
	t.Parallel()

	run := func() string {
		cmd := exec.CommandContext(t.Context(), "go", "test", "-run", "^TestMethodWordsIn_", "github.com/tobocop2/beehest/exampletest/local")
		cmd.Env = append(os.Environ(), "GOFLAGS=") //nolint:forbidigo // the go command needs the environment of the test

		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))

		return string(out)
	}

	run()

	assert.NotContains(t, run(), "(cached)")
}
