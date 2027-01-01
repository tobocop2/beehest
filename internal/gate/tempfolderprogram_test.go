package gate

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestRun_AGateProgramOnAFullTemporaryFolderGivesNoResult(t *testing.T) {
	t.Parallel()

	item, request := localItem(t, programCase{files: map[string]string{"tests_new.txt": "x\n"}})
	g := localProgramGate(t, item).WithProgramShell(func(context.Context, string, string, string) (string, int) {
		return "no space left\n", model.ExitDiskFull
	})

	result, err := g.Run(context.Background(), request)

	require.NoError(t, err)
	require.NotEmpty(t, result.Steps)

	for _, s := range result.Steps {
		assert.Equal(t, StatusUnknown, s.Status, s.Name)
	}

	assert.Contains(t, result.Report, "no space left")
	assert.NotContains(t, result.Report, "signal")
}
