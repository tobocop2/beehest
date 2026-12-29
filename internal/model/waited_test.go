package model_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestSplitWaited_TakesOnlyTheWaitOutOfTheError(t *testing.T) {
	t.Parallel()

	note, err := model.SplitWaited(fmt.Errorf("wait: %w", &model.WaitedError{Wait: "waits for a slot"}))
	assert.Equal(t, "the job reached `host.max_run` while it waited. At the last read it waits for a slot", note)
	require.NoError(t, err)

	other := errors.New("no link")
	note, err = model.SplitWaited(other)
	assert.Empty(t, note)
	assert.Equal(t, other, err)
}
