package gate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestNoResult_HoldsEachStepAsUnknownAndEndsTheReportWithTheReason(t *testing.T) {
	t.Parallel()

	ran := Result{Head: "abc123", Report: "ran", Steps: []Step{{Name: "command", Status: StatusFail}}}

	got := NoResult(model.Project{Gate: "make check"}, ran, ", and the disk is full")

	assert.False(t, got.Passed)
	assert.Equal(t, "abc123", got.Head)
	assert.Equal(t, "ran, and the disk is full", got.Report)
	require.NotEmpty(t, got.Steps)

	for _, step := range got.Steps {
		assert.Equal(t, StatusUnknown, step.Status, step.Name)
	}
}
