package cli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

func TestItemID_TheCommandLineRefusesABadIdWithTheSentenceOfEveryEntryPoint(t *testing.T) {
	t.Parallel()

	for _, id := range []string{"a b", "../x", "", "a-", "x/y"} {
		rig := newRig(t)

		code, _, stderr := rig.execute(t.Context(), "run", id)

		assert.Equal(t, 1, code, id)
		assert.Contains(t, stderr, model.BadItemSentence(id), id)
	}
}
