package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/step"
)

func TestStaleLines_ListsTheLinesThatNameNoBuiltinInTheirOrder(t *testing.T) {
	t.Parallel()

	rows := map[string]blockRow{"kept": {line: "kept: a", rank: 0}, "second": {line: "second: c", rank: 2}, "first": {line: "first: b", rank: 1}}

	assert.Equal(t, []string{"first: b", "second: c"}, staleLines(rows, []step.Builtin{{Name: "kept"}}))
}
