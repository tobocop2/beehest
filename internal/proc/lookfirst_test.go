package proc_test

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
)

func TestLookFirst_ReturnsTheFirstNameThatTheFoldersHoldAndTheErrorOfTheLastWhenNoneIsThere(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(dir, "second"), "#!/bin/sh\n"))
	require.NoError(t, exectest.Write(filepath.Join(dir, "third"), "#!/bin/sh\n"))

	got, err := proc.LookFirst([]string{"first", "second", "third"}, dir)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "second"), got, "the first name that the folders hold, not the last")

	_, err = proc.LookFirst([]string{"first", "missing"}, dir)
	require.ErrorIs(t, err, exec.ErrNotFound)

	got, err = proc.LookFirst(nil, dir)
	require.NoError(t, err, "no name is no error")
	assert.Empty(t, got)
}
