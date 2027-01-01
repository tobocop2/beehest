package examples_test

import (
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A person copies an example folder, so it holds no test of this repository. The tools of the remediation example are the source of a program.
func TestExampleFolders_HoldNoTestFile(t *testing.T) {
	t.Parallel()

	tools := 0

	require.NoError(t, fs.WalkDir(os.DirFS("."), ".", func(path string, _ fs.DirEntry, err error) error {
		switch {
		case err != nil || !strings.HasSuffix(path, "_test.go"):
			return err
		case strings.HasPrefix(path, "remediation/tools/"):
			tools++
		default:
			assert.Fail(t, "a test file in an example folder", "move examples/%s to exampletest/%s", path, path)
		}

		return nil
	}))

	assert.NotZero(t, tools, "the walk did not reach the tests of the tools, so it read another folder")
}
