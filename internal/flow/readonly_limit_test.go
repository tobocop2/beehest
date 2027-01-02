package flow

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

func TestAgentStep_AReadOnlyRerunAfterAProviderLimitStillSeesTheChangeOfTheLimitedRun(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	commitIn(t, h.trees.dir, "tracked.txt")
	h.flowIs(t, bodyFlow(`a = agent(name = "work", prompt = "prompts/work.md", model = "m", edits = False)`+"\n"+`command(run = ["show", "\n".join(a.violations)])`+"\n"))
	h.wall = func() time.Time { return limitReset }

	var (
		calls    atomic.Int32
		writeErr atomic.Pointer[error]
	)

	h.agents.result = func(AgentRequest) agent.Result {
		if calls.Add(1) == 1 {
			err := os.WriteFile(filepath.Join(h.trees.dir, "tracked.txt"), []byte("changed by the limited run"), 0o600)
			writeErr.Store(&err)

			return overloaded()
		}

		return exited
	}

	_, err := h.engine(t).Run(testItem, testProject)
	require.NoError(t, err)
	require.EqualValues(t, 2, calls.Load(), "the limited run and the rerun")
	require.NoError(t, *writeErr.Load(), "the limited run wrote the file")
	require.Len(t, h.commands.ran(), 1)
	assert.Contains(t, h.commands.ran()[0], "changed the item folder", "the rerun compares with the start of the call, not with the folder that the limited run left")
}
