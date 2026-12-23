package flow

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// The review of the pull request of another account runs the code of a stranger. Its agent gets a sandbox with no network, and the engine posts the review.
// The sandbox is what keeps the credentials from the agent: the plan of each sandbox denies the credential paths (TestSandboxPlan_TheEngineListHolds... in cmd/beehest).
// The post of the review is a step of the engine, so no command of the workflow runs either.

// reviewSandboxLine is the line of review_foreign that gives the review agent its sandbox.
const reviewSandboxLine = "        sandbox = sandbox(),\n"

// routeRunIn runs the entry pipeline of the example over a foreign pull request in the sandbox mode `mode`, after `edit` changed the text of review_foreign in the copy of the example.
func routeRunIn(t *testing.T, mode model.SandboxMode, edit func(function string) string) (*agentRig, ItemResult, error) {
	t.Helper()

	rig, _, file := routeRig(t, "dev", "OPEN", "[]")

	if edit != nil {
		text, err := os.ReadFile(file) //nolint:gosec // the path is the example copy that this test made in its own folder
		require.NoError(t, err)

		start := strings.Index(string(text), "def review_foreign(")
		end := start + strings.Index(string(text)[start:], "\ndef take_over(")
		require.Positive(t, start, "the example holds review_foreign")
		require.Greater(t, end, start, "take_over follows review_foreign")

		changed := string(text)[:start] + edit(string(text)[start:end]) + string(text)[end:]
		require.NotEqual(t, string(text), changed, "the edit changes the copy")
		require.NoError(t, os.WriteFile(file, []byte(changed), 0o600)) //nolint:gosec // the example copy of this test
	}

	engine := rig.h.engine(t)

	in, err := pinnedInput(engine.checker, testItem, testProject, file, RunSandbox(mode))
	require.NoError(t, err)

	in.Entry = "pipeline"
	result, err := engine.run(in)

	return rig, result, err
}

// reviewAgentOf returns the request of the foreign review agent, and fails unless there is exactly one.
func reviewAgentOf(t *testing.T, rig *agentRig) AgentRequest {
	t.Helper()

	var found []AgentRequest

	for _, request := range rig.h.agents.seen() {
		if strings.Contains(request.Prompt, foreignReviewMarker) {
			found = append(found, request)
		}
	}

	require.Len(t, found, 1, "the foreign review agent starts once")

	return found[0]
}

func TestForeignReviewSandbox_TheReviewAgentGetsASandboxWithNoNetworkAndNoCommandRuns(t *testing.T) {
	t.Parallel()

	// The mode off is a mode of the run, and a step with no sandbox keyword takes it. The review names its sandbox, so both modes give the same agent.
	for _, mode := range []model.SandboxMode{model.SandboxOn, model.SandboxOff} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()

			rig, result, err := routeRunIn(t, mode, nil)
			require.NoError(t, err)
			require.Equal(t, "foreign", childOf(t, result).Reason, "control: the run took the foreign review route")

			request := reviewAgentOf(t, rig)

			require.NotNil(t, request.Sandbox, "the review agent runs in a sandbox")
			assert.Empty(t, request.Sandbox.Network, "the review agent reaches no host")
			assert.Empty(t, rig.h.commands.requests, "no command step runs on this machine under the credential of the owner")
			require.Len(t, rig.h.forge.reviewed, 1, "the engine posts the review, and the agent does not")
		})
	}
}

// The controls change the review step as a person would, and the test must see each change. A test that stays green under them reads nothing.
func TestForeignReviewSandbox_AChangeToTheSandboxOfTheReviewStepIsSeen(t *testing.T) {
	t.Parallel()

	t.Run("a widened network list reaches the agent", func(t *testing.T) {
		t.Parallel()

		rig, _, err := routeRunIn(t, model.SandboxOn, func(function string) string {
			return strings.Replace(function, reviewSandboxLine, `        sandbox = sandbox(network = ["example.com"]),`+"\n", 1)
		})
		require.NoError(t, err)

		request := reviewAgentOf(t, rig)

		require.NotNil(t, request.Sandbox)
		assert.Equal(t, []string{"example.com"}, request.Sandbox.Network, "the control shows a network that the shipped step does not have")
	})

	t.Run("a step with no sandbox is refused in a sandboxed run and the review agent never starts", func(t *testing.T) {
		t.Parallel()

		rig, _, err := routeRunIn(t, model.SandboxOn, func(function string) string {
			return strings.Replace(function, reviewSandboxLine, "        sandbox = None,\n", 1)
		})

		require.ErrorIs(t, err, errUnsandboxed)
		assert.Zero(t, reviewAgents(rig), "no review agent started with no sandbox")
		assert.Empty(t, rig.h.forge.reviewed)
	})

	t.Run("a step that names its sandbox keeps it when the mode of the run is off", func(t *testing.T) {
		t.Parallel()

		rig, _, err := routeRunIn(t, model.SandboxOff, nil)
		require.NoError(t, err)

		off := reviewAgentOf(t, rig).Sandbox
		require.NotNil(t, off, "the step names its sandbox, so the mode off of the run does not remove it")
		assert.Empty(t, off.Network)

		// The control: a step with no sandbox keyword takes the mode of the run, and in the mode off that is no sandbox.
		rig, _, err = routeRunIn(t, model.SandboxOff, func(function string) string {
			return strings.Replace(function, reviewSandboxLine, "", 1)
		})
		require.NoError(t, err)
		assert.Nil(t, reviewAgentOf(t, rig).Sandbox, "control: without the keyword the mode off gives no sandbox, so the sandbox above comes from the keyword")
	})
}
