package gitreads

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

func TestGitLibraries_AHangupOfTheGroupDoesNotEndTheLinker(t *testing.T) {
	t.Parallel()

	underAGroupStop(t, "linker", "exit 0", func(t *testing.T, program string) {
		t.Helper()

		// The name of the fake linker is short, so that it fits the program header of /bin/sh.
		link := filepath.Join(shortDir(t), "ld")
		require.NoError(t, os.Symlink(program, link))

		_, err := gitLibraries(t.Context(), withInterpreter(t, link))

		require.NoError(t, err)
	})
}

func TestGitLibraries_ACancelEndsTheLinker(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	answered := filepath.Join(folder, "answered")
	require.NoError(t, exectest.Held(folder, "linker", ": > '"+answered+"'; exit 0"))

	link := filepath.Join(shortDir(t), "ld")
	require.NoError(t, os.Symlink(filepath.Join(folder, "linker"), link))

	_, err := gitLibraries(exectest.CancelOnStart(t.Context(), folder), withInterpreter(t, link))

	require.Error(t, err)
	assert.NoFileExists(t, answered, "the cancel did not end the program")
}
