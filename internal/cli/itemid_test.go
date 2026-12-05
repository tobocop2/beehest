package cli_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestItemID_TheCommandLineRefusesABadIdWithTheSentenceOfEveryEntryPoint(t *testing.T) {
	t.Parallel()

	for _, id := range []string{"a b", "../x", "", "a-", "x/y", "a-b c"} {
		rig := newRig(t)

		code, _, stderr := rig.execute(t.Context(), "run", id)

		assert.Equal(t, 1, code, id)
		assert.Contains(t, stderr, fmt.Sprintf(`%q: use an item id such as 12 or fix-login`, id), id)
	}
}
