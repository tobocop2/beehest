package flow

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestItemRead_OfParentRefusesATrackerWithNoParentRead(t *testing.T) {
	t.Parallel()

	h, r := readerHarness(t)
	r.parentErr = fmt.Errorf("project p: the tracker has no parent link: %w", model.ErrNoParentRead)

	_, err := walkBody(t, h, `item_read(of = "parent", name = "up")
`)

	require.ErrorIs(t, err, model.ErrNoParentRead)
	assert.Empty(t, h.commands.ran())
}

func TestItemRead_OfSelfOnATrackerWithNoParentReadGivesAnEmptyParent(t *testing.T) {
	t.Parallel()

	h, r := readerHarness(t)
	r.parentErr = fmt.Errorf("project p: the tracker has no parent link: %w", model.ErrNoParentRead)

	_, err := walkBody(t, h, `r = item_read(name = "own")
command(run = [r.id, r.fields["title"], r.comments[1]["text"], "[" + r.parent + "]", str(r.found), str(len(r.comments))])
`)

	require.NoError(t, err)
	assert.Equal(t, []string{testItem + " a title second [] True 2"}, h.commands.ran())
}
