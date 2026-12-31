package workdir_test

import (
	"flag"
	"io/fs"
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
