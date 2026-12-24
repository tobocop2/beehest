package cli_test

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/stubgen"
)

// `make docs-blocks` rewrites the documents: it runs this test with -update-blocks.
var updateBlocks = flag.Bool("update-blocks", false, "rewrite the generated lists of the building blocks")

func TestBuildingBlocks_TheDocumentsAreCurrent(t *testing.T) {
	t.Parallel()

	readme, page, err := stubgen.Blocks(modules())
	require.NoError(t, err)

	for name, generated := range map[string]string{"README.md": readme, filepath.Join("docs", "building-blocks.md"): page} {
		path := filepath.Join("..", "..", name)

		current, err := os.ReadFile(path) //nolint:gosec // a fixed document of this repository
		require.NoError(t, err)

		want, err := stubgen.Splice(string(current), generated)
		require.NoError(t, err, name)

		if *updateBlocks {
			require.NoError(t, os.WriteFile(path, []byte(want), 0o644)) //nolint:gosec // a document of the repository is readable by all
		}

		assert.True(t, *updateBlocks || want == string(current), "%s is old. Run `make docs-blocks` and commit the result.", name)
	}
}
