package gitreads

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// evaluated returns path with its links resolved.
func evaluated(t *testing.T, path string) string {
	t.Helper()

	real, err := filepath.EvalSymlinks(path)
	require.NoError(t, err)

	return real
}
