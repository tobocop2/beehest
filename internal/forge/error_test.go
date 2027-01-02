package forge_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
)

func TestHeadMovedError_NamesBothHeadsAndMatchesItsCause(t *testing.T) {
	t.Parallel()

	err := &forge.HeadMovedError{PR: 7, Want: "aaaa", Head: "bbbb"}

	require.ErrorIs(t, err, forge.ErrHeadMoved)
	require.EqualError(t, err, "pull request 7: the head of the pull request moved from aaaa to bbbb. No review was posted")
}
