package gemini_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/agenttest"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/model"
)

func TestAdapter_PassesTheConformanceSuite(t *testing.T) {
	t.Parallel()

	agenttest.TestAdapter(t, func() agent.Adapter { return gemini.New(noFile) }, agenttest.WithLaunchArgs())
}

func TestName_IsTheNameThatAStepChoosesTheAgentBy(t *testing.T) {
	t.Parallel()

	assert.Equal(t, gemini.Name, model.Agent("gemini"))
}

func TestProfile_RunsStreamJSONResumesWithTheFlagAndHasNoWindows(t *testing.T) {
	t.Parallel()

	p := gemini.New(noFile).Profile()

	assert.Equal(t, "gemini", p.Binary)
	assert.Equal(t, []string{"--output-format", "stream-json"}, p.Args)
	assert.Equal(t, []string{"--approval-mode", "yolo"}, p.EditArgs)
	assert.Equal(t, []string{"--approval-mode", "plan"}, p.NoEditArgs)
	assert.Equal(t, []string{"--resume", "sid"}, p.Resume("sid"))
	assert.False(t, p.ResumeLast, "resume is a flag")
	assert.Equal(t, "--model", p.ModelFlag)
	assert.Equal(t, []string{"GEMINI_CLI_HOME"}, p.ConfigVars)
	assert.Equal(t, ".", p.ConfigHome)
	assert.Equal(t, ".gemini", p.LoginDir)
	assert.Equal(t, "0.72.0", p.SupportedFrom)
	assert.Equal(t, "0.73.0", p.SupportedBefore)
}

func TestProfile_AStepWithASandboxPlanStartsAndTheWholeCliRunsUnderTheEnforcer(t *testing.T) {
	t.Parallel()

	p := gemini.New(noFile).Profile()

	assert.True(t, p.Sandbox, "a step with a sandbox plan starts")
	assert.True(t, p.Confine, "the runner starts the whole CLI under the enforcer, as for OpenCode")
	assert.Equal(t, []string{".gemini/oauth_creds.json", ".gemini/google_accounts.json"}, p.Seed, "the two login files only: the settings file of the operator can hold a hook")
	assert.Equal(t, "false", gemini.New(noFile).Sandbox(agent.SandboxPlan{Work: "/work", Temp: "/tmp/plan"}, agent.LaunchInput{RunDir: t.TempDir()}).Env["GEMINI_SANDBOX"], "the native sandbox stays off")
}

func TestProfile_HasNoCostCapNoSessionTotalAndNoUsageWindow(t *testing.T) {
	t.Parallel()

	p := gemini.New(noFile).Profile()

	assert.Empty(t, p.BudgetFlag)
	assert.False(t, p.StreamsCost)
	assert.Nil(t, p.SessionTotal, "the tokens of a result line are those of one process")
	assert.Nil(t, p.SkillLine)
	assert.Empty(t, p.Windows)
	assert.Zero(t, p.DefaultTimeout)
}

func TestTranscriptPath_IsAPathInsideTheLoginFolderThatNoFileHolds(t *testing.T) {
	t.Parallel()

	assert.Equal(t, filepath.Join("/cfg", ".gemini", "tmp", "sid"), gemini.New(noFile).TranscriptPath("/cfg", "/work", "sid"))
}

func TestReadUsage_IsUnknownBecauseTheAdapterReadsNoWindow(t *testing.T) {
	t.Parallel()

	reading := gemini.New(noFile).ReadUsage(t.Context(), model.Runner{})

	assert.Equal(t, agent.NoUsage(gemini.Name), reading)
}
