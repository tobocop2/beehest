package model_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

func TestLogEnd_AReadOfTheLimitStartsAtAWholeWord(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "half a line", model.LogEnd("half a line", 12), "a shorter read is the whole log")
	assert.Equal(t, model.CutNote+"next line", model.LogEnd("rstuvwxyz next line", 19))
	assert.Equal(t, model.CutNote, model.LogEnd("onlyoneword", 11))
	assert.Empty(t, model.LogEnd("", 16))
}

func TestIsCutNote_EveryLineThatSaysThatTheStartIsCut(t *testing.T) {
	t.Parallel()

	for _, line := range []string{model.CutNote, model.DroppedStart + "\n", model.KeptNote(16384)} {
		assert.True(t, model.IsCutNote(line), line)
	}

	for _, line := range []string{"ok\n", "Only the last test failed.\n", "3 bytes of the output are kept.\n", ""} {
		assert.False(t, model.IsCutNote(line), line)
	}
}
