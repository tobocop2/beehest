package gaterun

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSandbox_JudgeGivesTheResultWhileTheFoldersOfTheCommandAreThere(t *testing.T) {
	t.Parallel()

	var worked string

	box := boxOver(t, &recorder{during: func(dir string) { worked = dir }})
	box.Judge = func(_ context.Context, out string, code int) (string, int) {
		_, err := os.Stat(worked)
		assert.NoError(t, err, "the folder that the command ran in")

		return out + "judged\n", code + 7
	}

	out, code := box.RunGate(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

	assert.Equal(t, 7, code)
	assert.Contains(t, out, "judged\n")
}
