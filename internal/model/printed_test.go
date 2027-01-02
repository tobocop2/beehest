package model_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

func TestPrinted_HoldsWhatACommandOfItsContextPrinted(t *testing.T) {
	t.Parallel()

	ctx, printed := model.KeepPrinted(context.Background())
	assert.Empty(t, printed.Text(), "no command ran")

	model.SetPrinted(ctx, "boom\n")

	assert.Equal(t, "boom\n", printed.Text())
}

func TestPrinted_AContextThatKeepsNoneTakesNoText(t *testing.T) {
	t.Parallel()

	_, printed := model.KeepPrinted(context.Background())

	model.SetPrinted(context.Background(), "boom\n")

	assert.Empty(t, printed.Text())
}
