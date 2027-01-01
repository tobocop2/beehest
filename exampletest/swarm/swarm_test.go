package swarm_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow/workflowtest"
)

// The queue holds an item of another person. It takes OWNER_LOGIN as the owner only when the swarm names it in own, which matters when the tracker token is the token of a bot.
func TestQueue_TheSwarmNamesOwnerLoginAsItsOwnLogin(t *testing.T) {
	t.Parallel()

	text, err := os.ReadFile("workflow.star")
	require.NoError(t, err)

	calls, err := workflowtest.CallsTo("workflow.star", text, "queue")
	require.NoError(t, err)
	require.Len(t, calls, 1)

	assert.Equal(t, []string{"logins", "OWNER_LOGIN"}, workflowtest.Literals(calls[0].Args["own"]))
}
