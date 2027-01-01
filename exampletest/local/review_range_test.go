package local_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The template of beehest init is held equal to this folder by another test, so these two files are the three review prompts.
func TestReviewPrompts_EachNamesTheWholeRangeOfTheItemInTheSameWords(t *testing.T) {
	t.Parallel()

	here, err := os.ReadFile("prompts/review.md")
	require.NoError(t, err)

	other, err := os.ReadFile("../opencode-local/prompts/review.md")
	require.NoError(t, err)

	assert.Equal(t, string(here), string(other), "the review prompts of examples/local and examples/opencode-local differ")
	assert.Contains(t, string(here), "`git diff {{ .since }}...{{ .head }}`")
}
