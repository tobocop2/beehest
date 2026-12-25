package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestItemList_ARowNamesTheOtherPeopleThatHoldTheItem(t *testing.T) {
	t.Parallel()

	h, _ := queueHarness(t, []model.Item{assignedItem("21", "ann,bob", "bob")})
	file := "def main(item):\n    command(name = \"seen\", run = [\"seen\", item_list().items[0][\"held_by\"]])\n"

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, file), modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{"seen bob"}, h.commands.ranBy(testItem))
}
