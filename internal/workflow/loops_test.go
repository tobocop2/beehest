package workflow_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.starlark.net/syntax"

	"github.com/tobocop2/beehest/internal/workflow"
)

func TestSourcesInLoop_IsTrueInTheBodyOfALoopAndInAComprehension(t *testing.T) {
	t.Parallel()

	sources, _ := opened(t, map[string]string{"workflow.star": `def main(item):
    a = 1
    for x in range(2):
        b = x
        if b:
            c = b
    d = [str(y) for y in range(3)]
    return d
`})

	name := "workflow.star"

	for text, c := range map[string]struct {
		line, col int32
		want      bool
	}{
		"before the loop":       {2, 9, false},
		"the head of the loop":  {3, 19, false},
		"the body of the loop":  {4, 13, true},
		"a block in the body":   {6, 17, true},
		"in a comprehension":    {7, 13, true},
		"left of comprehension": {7, 5, false},
		"after the loops":       {8, 12, false},
	} {
		require.Equal(t, c.want, sources.InLoop(syntax.MakePosition(&name, c.line, c.col)), text)
	}
}

// TestSourcesInLoop_IsTrueForAFileThatDoesNotParse opens the pinned files without a parse, so a file can hold bytes that are no Starlark.
func TestSourcesInLoop_IsTrueForAFileThatDoesNotParse(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "workflow.star")
	text := []byte("def main(:\n")
	require.NoError(t, os.WriteFile(file, text, 0o600))

	sources, err := workflow.Open(file, []workflow.PinnedFile{{Path: "workflow.star", SHA256: fmt.Sprintf("%x", sha256.Sum256(text))}})
	require.NoError(t, err)

	name := "workflow.star"
	require.True(t, sources.InLoop(syntax.MakePosition(&name, 1, 1)))
}
