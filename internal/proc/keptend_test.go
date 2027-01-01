package proc_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/proc"
)

func TestWithKeptEnd_ACallKeepsTheLastBytesOfEachStreamAndItsExitCode(t *testing.T) {
	t.Parallel()

	ctx := proc.WithKeptEnd(t.Context(), 4)

	long := shellWithLimit(2).Run(ctx, []string{"-c", "printf 'abc efgh'; printf '123456 78' >&2; exit 3"})
	assert.Equal(t, 3, long.ExitCode)
	assert.Equal(t, droppedLine+"efgh", long.Stdout, "the end is kept, also a part of a line")
	assert.Equal(t, droppedLine+"78", long.Stderr, "the rest of a word that the limit cuts goes too")

	short := shellWithLimit(2).Run(ctx, []string{"-c", "printf 'a\\377b'"})
	assert.Equal(t, "a\xffb", short.Stdout, "a short output is as the program printed it")
}

func TestExecRunner_TheNoteOfALongOutputGivesExitCode0ForAProgramWhoseChildKeptTheOutput(t *testing.T) {
	t.Parallel()

	got := shellWithLimit(4).Run(t.Context(), []string{"-c", "echo 12345678; sleep 5 & exit 0"})

	assert.True(t, got.OutputOpen)
	assert.Contains(t, got.Stderr, "ended with exit code 0, so the output is not whole")
}
