package gitreads

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGitLibraries_AHangupOfTheGroupDoesNotEndTheLinker(t *testing.T) {
	t.Parallel()

	underAGroupStop(t, "linker", "exit 0", func(t *testing.T, program string) {
		// The name of the fake linker is short, so that it fits the program header of /bin/sh.
		link := filepath.Join(shortDir(t), "ld")
		require.NoError(t, os.Symlink(program, link))

		_, err := gitLibraries(t.Context(), withInterpreter(t, link))

		require.NoError(t, err)
	})
}
