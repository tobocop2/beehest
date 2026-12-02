package codex_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/agenttest"
	"github.com/tobocop2/beehest/internal/agent/codex"
	"github.com/tobocop2/beehest/internal/model"
)

func TestAdapter_PassesTheConformanceSuite(t *testing.T) {
	t.Parallel()

	agenttest.TestAdapter(t, func() agent.Adapter { return codex.New() }, agenttest.WithLaunchArgs())
}

func TestProfile_RunsExecJSONWithTheNativeSandboxAndResumesWithASubcommand(t *testing.T) {
	t.Parallel()

	p := codex.New().Profile()

	assert.Equal(t, "codex", p.Binary)
	assert.Equal(t, []string{"exec", "--json"}, p.Args)
	assert.Equal(t, []string{"--sandbox", "workspace-write"}, p.EditArgs)
	assert.Equal(t, []string{"--sandbox", "read-only"}, p.NoEditArgs)
	assert.Equal(t, []string{"resume", "sid"}, p.Resume("sid"))
	assert.True(t, p.ResumeLast)
	assert.Equal(t, []string{"CODEX_HOME"}, p.ConfigVars)
	assert.Equal(t, ".codex", p.ConfigHome)
	assert.Equal(t, "--model", p.ModelFlag)
}

func TestProfile_HasNoSandboxPlanNoCostCapNoSkillLineAndTheRangeOfTheFirstReleaseWithOnFailure(t *testing.T) {
	t.Parallel()

	p := codex.New().Profile()

	assert.False(t, p.Sandbox)
	assert.False(t, p.Confine)
	assert.Empty(t, p.BudgetFlag)
	assert.False(t, p.StreamsCost)
	assert.Nil(t, p.SkillLine)
	assert.Equal(t, "0.173.0", p.SupportedFrom)
	assert.Equal(t, "0.174.0", p.SupportedBefore)
	assert.True(t, p.GuardPosixOnly)
	assert.NotNil(t, p.Preflight)
	assert.Positive(t, p.DefaultTimeout)
}

func TestProfile_DeclaresNoUsageWindowBecauseTheUsageIsUnknown(t *testing.T) {
	t.Parallel()

	assert.Empty(t, codex.New().Profile().Windows)

	_, known := codex.New().ReadUsage(t.Context(), model.Runner{Name: "c", Agent: codex.Name}).Usage()
	assert.False(t, known)
}

func TestTranscriptPath_IsAPathThatNoFileHoldsForEachSession(t *testing.T) {
	t.Parallel()

	assert.Equal(t, filepath.Join("/login", "sessions", "s1"), codex.New().TranscriptPath("/login", "/work", "s1"))
}
