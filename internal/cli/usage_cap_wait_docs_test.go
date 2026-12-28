package cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The wait on a usage cap is one durable sleep, so the page and the help must say that a new runner
// or a raised cap does not wake it and name the remedy.
var usageCapWaitClauses = []string{
	"does not read the pool again before the reset",
	"a new runner or a raised cap does not wake it",
	"beehest cancel --run",
	"then start a new run",
}

func TestRunHelp_SaysThatAWaitOnAUsageCapDoesNotReadThePoolAgain(t *testing.T) {
	t.Parallel()

	_, stdout, _ := newRig(t).execute(t.Context(), "run", "--help")

	for _, clause := range usageCapWaitClauses {
		assert.Contains(t, stdout, clause)
	}
}

func TestRuntimeChecksDoc_SaysThatAWaitOnAUsageCapDoesNotReadThePoolAgain(t *testing.T) {
	t.Parallel()

	page, err := os.ReadFile(filepath.Join("..", "..", "docs", "design", "runtime-checks.md"))
	require.NoError(t, err)

	for _, clause := range usageCapWaitClauses {
		assert.Contains(t, string(page), clause)
	}
}
