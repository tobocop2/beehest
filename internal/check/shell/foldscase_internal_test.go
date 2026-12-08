package shell

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNearestFolder_IsTheFolderItselfTheFolderOfAFileOrTheNearestParentThatExists(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	for name, c := range map[string]struct{ in, want string }{
		"folder":             {dir, dir},
		"unclean_folder":     {dir + "/x/..", dir},
		"file":               {file, dir},
		"missing_one_level":  {filepath.Join(dir, "a"), dir},
		"missing_many":       {filepath.Join(dir, "a", "b", "c"), dir},
		"below_a_file":       {filepath.Join(file, "x"), dir},
		"missing_from_root":  {"/no-such-root-folder-zz/a", "/"},
		"the_root":           {"/", "/"},
		"relative_no_folder": {"no-such-folder-zz", "."},
	} {
		assert.Equal(t, c.want, nearestFolder(c.in), name)
	}
}
