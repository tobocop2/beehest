package model_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestBlock_ReadsTheKeysTheCallGave(t *testing.T) {
	t.Parallel()

	block := model.NewBlock("p.star:3:5", []model.BlockEntry{model.TextEntry("user", "ci"), model.WholeEntry("port", 22)})

	user, given := block.Text("user")
	assert.True(t, given)
	assert.Equal(t, "ci", user)

	port, given := block.Whole("port")
	assert.True(t, given)
	assert.Equal(t, 22, port)

	_, given = block.Text("port")
	assert.False(t, given, "a whole-number key is no text key")

	_, given = block.Whole("user")
	assert.False(t, given, "a text key is no whole-number key")

	_, given = block.Text("zone")
	assert.False(t, given)

	assert.Equal(t, "p.star:3:5", block.At())
}

func TestBlock_ANilBlockHoldsNothing(t *testing.T) {
	t.Parallel()

	var block *model.Block

	_, text := block.Text("user")
	_, whole := block.Whole("port")

	assert.False(t, text)
	assert.False(t, whole)
	assert.Empty(t, block.At())
	assert.Equal(t, "<nil>", block.String())
}

func TestBlock_StringListsTheKeysInOrderAndLeavesOutThePosition(t *testing.T) {
	t.Parallel()

	one := model.NewBlock("a.star:1:1", []model.BlockEntry{model.WholeEntry("port", 22), model.TextEntry("user", "ci")})
	other := model.NewBlock("b.star:9:9", []model.BlockEntry{model.TextEntry("user", "ci"), model.WholeEntry("port", 22)})

	assert.Equal(t, `{port=22 user="ci"}`, one.String())
	assert.Equal(t, one.String(), other.String())
}

func TestBlock_JSONHoldsTheEntriesAndNotThePosition(t *testing.T) {
	t.Parallel()

	one, err := json.Marshal(map[string]*model.Block{"b": model.NewBlock("a.star:1:1", []model.BlockEntry{model.TextEntry("user", "ci")})})
	require.NoError(t, err)

	other, err := json.Marshal(map[string]*model.Block{"b": model.NewBlock("z.star:7:7", []model.BlockEntry{model.TextEntry("user", "ci")})})
	require.NoError(t, err)

	changed, err := json.Marshal(map[string]*model.Block{"b": model.NewBlock("a.star:1:1", []model.BlockEntry{model.TextEntry("user", "root")})})
	require.NoError(t, err)

	assert.JSONEq(t, `{"b":"{user=\"ci\"}"}`, string(one))
	assert.Equal(t, string(one), string(other), "the position is not part of the encoding")
	assert.NotEqual(t, string(one), string(changed), "a changed entry changes the encoding")
}

func TestBlock_ATrueOrFalseKeyReadsAsABoolAndAsNeitherTextNorWhole(t *testing.T) {
	t.Parallel()

	block := model.NewBlock("p.star:3:5", []model.BlockEntry{model.BoolEntry("spot", true), model.BoolEntry("warm", false), model.TextEntry("user", "ci")})

	spot, given := block.Bool("spot")
	assert.True(t, given)
	assert.True(t, spot)

	warm, given := block.Bool("warm")
	assert.True(t, given, "a key that the call set to False is given")
	assert.False(t, warm)

	_, given = block.Bool("user")
	assert.False(t, given, "a text key is no bool key")

	_, given = block.Text("spot")
	assert.False(t, given, "a bool key is no text key")

	_, given = block.Whole("spot")
	assert.False(t, given, "a bool key is no whole-number key")

	_, given = block.Bool("zone")
	assert.False(t, given)

	assert.Equal(t, `{spot=true user="ci" warm=false}`, block.String())

	var none *model.Block

	_, given = none.Bool("spot")
	assert.False(t, given)
}
