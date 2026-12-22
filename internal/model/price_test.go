package model_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

func TestPriceFree_IsTrueOnlyWhenAllThreePricesAreZero(t *testing.T) {
	t.Parallel()

	assert.True(t, model.Price{}.Free())

	for name, price := range map[string]model.Price{
		"input":        {Input: 1},
		"cached_input": {CachedInput: 1},
		"output":       {Output: 1},
	} {
		assert.False(t, price.Free(), name)
	}
}
