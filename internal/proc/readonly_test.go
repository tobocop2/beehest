package proc_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/proc"
)

func TestReadOnly_IsTrueOnlyForAContextThatWithReadOnlyMarked(t *testing.T) {
	t.Parallel()

	marked := proc.WithReadOnly(t.Context())
	child, cancel := context.WithCancel(marked)
	defer cancel()

	assert.False(t, proc.ReadOnly(t.Context()))
	assert.True(t, proc.ReadOnly(marked))
	assert.True(t, proc.ReadOnly(child), "a limit on the call keeps the mark")
}

func TestExecRunner_ACommandThatEndsWellWithItsOutputHeldOpenSetsOutputOpen(t *testing.T) {
	t.Parallel()

	sh := proc.ExecRunner{Binary: "sh"}

	assert.True(t, sh.Run(t.Context(), []string{"-c", "sleep 5 & exit 0"}).OutputOpen)
	assert.False(t, sh.Run(t.Context(), []string{"-c", "sleep 5 & exit 3"}).OutputOpen, "the command failed, so its exit code says enough")
	assert.False(t, sh.Run(t.Context(), []string{"-c", "exit 0"}).OutputOpen)
	assert.False(t, proc.ExecRunner{Binary: "no-such-program"}.Run(t.Context(), nil).OutputOpen, "a program that is not found has no output")
}
