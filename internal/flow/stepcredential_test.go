package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestWalk_TheCredentialOfACommandReachesTheRunnerAsANameOnly(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	_, err := walkBody(t, h, "command(run = [\"a\"], sandbox = sandbox(network = [\"api.example.org\"], credential = \"notes\"))\n")

	require.NoError(t, err)
	require.Len(t, h.commands.requests, 1)
	assert.Equal(t, &model.Sandbox{Network: []string{"api.example.org"}, Credential: "notes"}, h.commands.requests[0].Sandbox)
}

func TestWalk_ASandboxWhoseCredentialIsNoneNamesNoCredential(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	_, err := walkBody(t, h, "command(run = [\"a\"], sandbox = sandbox(credential = None))\n")

	require.NoError(t, err)
	require.Len(t, h.commands.requests, 1)
	assert.Equal(t, &model.Sandbox{}, h.commands.requests[0].Sandbox)
}

func TestWalk_TheSandboxOfAWriteHoldsForItsReadBackToo(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.commands.reply = nil
	_, err := walkBody(t, h, "write(run = [\"w\"], read_back = [\"r\"], sandbox = sandbox(credential = \"notes\"))\n")

	require.NoError(t, err)
	require.NotEmpty(t, h.commands.requests)

	for _, request := range h.commands.requests {
		assert.Equal(t, &model.Sandbox{Credential: "notes"}, request.Sandbox, request.Run)
	}
}

func TestWalk_TheSandboxOfAWriteHoldsForItsUndoToo(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	_, err := walkBody(t, h, "write(run = [\"w\"], undo = [\"u\"], sandbox = sandbox(credential = \"notes\"))\nfail(\"x\")\n")

	require.Error(t, err)
	require.Equal(t, []string{"w", "u"}, h.commands.ran())

	for _, request := range h.commands.requests {
		assert.Equal(t, &model.Sandbox{Credential: "notes"}, request.Sandbox, request.Run)
	}
}

func TestGateAt_ACommandWithACredentialIsRefusedAtTheFetchedHead(t *testing.T) {
	t.Parallel()

	h := pullHarness(t)

	_, err := walkText(t, h, bodyFlow("f = pr_fetch(pr = 41)\ncommand(run = [\"make\"], at = f.head, sandbox = sandbox(credential = \"notes\"))\n"))

	require.ErrorContains(t, err, "a step with a credential cannot use at")
	assert.Empty(t, h.commands.requests)
}

func TestForeignCode_ACommandWithACredentialStartsNowhere(t *testing.T) {
	t.Parallel()

	h, _ := foreignHarness(t, originOf("issue", "CONTRIBUTOR"))

	err := runInSandbox(t, h, "command(run = [\"make\"], sandbox = sandbox(credential = \"notes\"))\n")

	require.ErrorContains(t, err, "sandbox cannot be used together with host")
	assert.Empty(t, h.commands.requests)
}

func TestWalk_ACredentialThatTheStepCannotHoldIsRefusedBeforeAnythingRuns(t *testing.T) {
	t.Parallel()

	const box = "sandbox = sandbox(credential = \"notes\")"

	for name, test := range map[string]struct{ call, want string }{
		"an agent step":          {`agent(prompt = "p", model = "m", ` + box + `)`, "an agent step gets no credential"},
		"the token variable":     {`command(run = ["a"], env = {"GH_TOKEN": "x"}, ` + box + `)`, "env cannot set `GH_TOKEN`"},
		"the other token name":   {`write(run = ["a"], env = {"GITHUB_TOKEN": "x"}, ` + box + `)`, "env cannot set `GITHUB_TOKEN`"},
		"the config folder":      {`command(run = ["a"], env = {"GH_CONFIG_DIR": "x"}, ` + box + `)`, "env cannot set `GH_CONFIG_DIR`"},
		"the writer":             {`command(run = ["a"], sandbox = sandbox(credential = str("writer")))`, "belongs to the engine"},
		"an empty name":          {`command(run = ["a"], sandbox = sandbox(credential = str("")))`, "is not the name of a credential"},
		"a number":               {`command(run = ["a"], sandbox = sandbox(credential = len("ab")))`, "credential must be a text, not int"},
		"the stdin of a command": {`command(run = ["a"], stdin = str("x"), ` + box + `)`, "together with stdin"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			_, err := walkBody(t, h, test.call+"\n")

			require.ErrorContains(t, err, test.want)
			assert.Empty(t, h.commands.requests)
		})
	}
}
