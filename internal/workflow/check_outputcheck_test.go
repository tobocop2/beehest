package workflow_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheck_AnOutputCheckThatIsNoFunctionIsRefused(t *testing.T) {
	t.Parallel()

	got := checkText(t, "def main(item):\n    agent(prompt = \"p\", model = \"m\", outputs = [\"v\"], output_check = 3)\n")

	require.NotEmpty(t, got)
	assert.Contains(t, got[0], "output_check must be a function of one argument, the result of the step, and it is a int")
}

func TestCheck_AnOutputCheckThatIsAFunctionOrNoneIsAccepted(t *testing.T) {
	t.Parallel()

	got := checkText(t, "def main(item):\n"+
		"    agent(prompt = \"p\", model = \"m\", outputs = [\"v\"], output_check = lambda result: \"\")\n"+
		"    agent(prompt = \"p\", model = \"m\", outputs = [\"v\"], output_check = None)\n")

	assert.Empty(t, got)
}
