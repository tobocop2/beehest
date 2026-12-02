package chatcommands_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/chatcommands"
)

func TestAll_ListsTheFiveCommandsWithABody(t *testing.T) {
	t.Parallel()

	var names []string
	for _, c := range chatcommands.All() {
		names = append(names, c.Name)
		assert.NotEmpty(t, c.Help, c.Name)
		assert.NotEmpty(t, c.ArgHint, c.Name)
		assert.NotEmpty(t, c.Runs, c.Name)
		assert.Contains(t, c.Body, "$ARGUMENTS", c.Name)
	}
	assert.Equal(t, []string{"queue", "run", "status", "answer", "cancel"}, names)
}

func TestText_ReplacesEachCommandReference(t *testing.T) {
	t.Parallel()

	c := chatcommands.Command{Body: "run {{cmd status}} then {{cmd run}} or {{cmd other}}"}
	got := c.Text(func(name string) string { return "/x-" + name })
	assert.Equal(t, "run /x-status then /x-run or {{cmd other}}", got)
}
