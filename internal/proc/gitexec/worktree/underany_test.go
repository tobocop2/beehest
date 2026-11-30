package worktree

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestUnderAny_AChildWhoseNameStartsWithTwoDotsLiesUnderTheFolder(t *testing.T) {
	t.Parallel()

	roots := []string{"/gates", "/real/gates"}

	assert.True(t, underAny(roots, "/gates/..x", insideName))
	assert.True(t, underAny(roots, "/real/gates/a/..x/b", insideName))
	assert.True(t, underAny(roots, "/gates/work", insideName))
}

func TestUnderAny_TheFolderItselfAndItsSiblingsAreNotUnderIt(t *testing.T) {
	t.Parallel()

	roots := []string{"/gates"}

	assert.False(t, underAny(roots, "/gates", insideName))
	assert.False(t, underAny(roots, "/gates-other/work", insideName))
	assert.False(t, underAny(roots, "/other", insideName))
	assert.False(t, underAny(nil, "/gates/work", insideName))
	assert.False(t, underAny(roots, "/gates/", insideName))
	assert.False(t, underAny(roots, "/gates/..", insideName))
	assert.False(t, underAny(roots, "/gates/../other", insideName))
	assert.False(t, underAny(roots, "..", insideName))
}

func TestUnderAny_ARootThatReachesTheFolderThroughALinkMatchesByBothNames(t *testing.T) {
	t.Parallel()

	roots := []string{"/link/gates", "/real/gates"}

	assert.True(t, underAny(roots, "/link/gates/w", insideName))
	assert.True(t, underAny(roots, "/real/gates/w", insideName))
	assert.True(t, underAny(roots, "/real/gates/..x", insideName))
	assert.False(t, underAny(roots, "/link/gates", insideName))
	assert.False(t, underAny(roots, "/real/gates/", insideName))
	assert.False(t, underAny(roots, "/real/gates/../w", insideName))
}
