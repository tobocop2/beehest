package gemini_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/agenttest"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/model"
)

func TestAdapter_PassesTheConformanceSuite(t *testing.T) {
	t.Parallel()

	agenttest.TestAdapter(t, func() agent.Adapter { return gemini.New() }, agenttest.WithLaunchArgs())
}

func TestName_IsTheNameThatAStepChoosesTheAgentBy(t *testing.T) {
	t.Parallel()

	assert.Equal(t, gemini.Name, model.Agent("gemini"))
}

func TestProfile_RunsStreamJSONResumesWithTheFlagAndHasNoWindows(t *testing.T) {
	t.Parallel()

	p := gemini.New().Profile()

	assert.Equal(t, "gemini", p.Binary)
	assert.Equal(t, []string{"--output-format", "stream-json"}, p.Args)
	assert.Equal(t, []string{"--approval-mode", "yolo"}, p.EditArgs)
	assert.Equal(t, []string{"--approval-mode", "plan"}, p.NoEditArgs)
	assert.Equal(t, []string{"--resume", "sid"}, p.Resume("sid"))
	assert.False(t, p.ResumeLast, "resume is a flag")
	assert.Equal(t, "--model", p.ModelFlag)
	assert.Equal(t, []string{"GEMINI_CLI_HOME"}, p.ConfigVars)
	assert.Equal(t, ".", p.ConfigHome)
	assert.Equal(t, []string{".gemini/oauth_creds.json", ".gemini/google_accounts.json"}, p.Seed, "a guarded step copies the login and no settings file of the owner")
	assert.True(t, p.GuardPosixOnly)
	assert.NotNil(t, p.Preflight)
	assert.Equal(t, "0.72.0", p.SupportedFrom)
	assert.Equal(t, "0.73.0", p.SupportedBefore)
}

func TestProfile_HasNoSandboxPlanNoCostCapNoSessionTotalAndNoUsageWindow(t *testing.T) {
	t.Parallel()

	p := gemini.New().Profile()

	assert.False(t, p.Sandbox)
	assert.False(t, p.Confine)
	assert.Empty(t, p.BudgetFlag)
	assert.False(t, p.StreamsCost)
	assert.Nil(t, p.SessionTotal, "the tokens of a result line are those of one process")
	assert.Nil(t, p.SkillLine)
	assert.Empty(t, p.Windows)
	assert.Zero(t, p.DefaultTimeout)
}

func TestTranscriptPath_IsAPathInsideTheLoginFolderThatNoFileHolds(t *testing.T) {
	t.Parallel()

	assert.Equal(t, filepath.Join("/cfg", ".gemini", "tmp", "sid"), gemini.New().TranscriptPath("/cfg", "/work", "sid"))
}

func TestReadUsage_IsUnknownBecauseTheAdapterReadsNoWindow(t *testing.T) {
	t.Parallel()

	reading := gemini.New().ReadUsage(t.Context(), model.Runner{})

	assert.Equal(t, agent.NoUsage(gemini.Name), reading)
}

func TestDecodeHook_ReadsTheBeforeToolEvent(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("testdata", "beforetool.json"))
	require.NoError(t, err)

	call, err := gemini.DecodeHook(string(raw))
	require.NoError(t, err)
	assert.Equal(t, agent.HookCall{Dir: "/work", Command: "git add -A"}, call)
}

func TestDecodeHook_RefusesAnotherToolAnEmptyCommandAndTextThatIsNotJSON(t *testing.T) {
	t.Parallel()

	for name, input := range map[string]string{
		"other_tool":    `{"cwd":"/work","tool_name":"write_file","tool_input":{"command":"git add -A"}}`,
		"empty_command": `{"cwd":"/work","tool_name":"run_shell_command","tool_input":{"command":""}}`,
		"not_json":      "not json",
	} {
		_, err := gemini.DecodeHook(input)

		require.Error(t, err, name)
	}
}
