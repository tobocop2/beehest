package codex_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/codex"
)

func TestPlain_WithNoOutputFileAddsNothing(t *testing.T) {
	t.Parallel()

	assert.Equal(t, agent.Launch{}, codex.New().Plain(agent.LaunchInput{RunDir: "/run", Skills: []string{"/skill"}, Subagents: true}))
}

func TestPlain_OpensTheFolderOfEachOutputFileOnce(t *testing.T) {
	t.Parallel()

	launch := codex.New().Plain(agent.LaunchInput{RunDir: "/run", Write: []string{"/out/b/x.json", "/out/a/y.json", "/out/b/z.json"}, Subagents: true})

	assert.Equal(t, []string{"--add-dir", "/out/a", "--add-dir", "/out/b"}, launch.Args)
	assert.Empty(t, launch.Env)
	assert.Empty(t, launch.Files)
}

func TestPlain_ARunThatMayStartNoSubagentTurnsBothFeaturesOffBeforeTheFolders(t *testing.T) {
	t.Parallel()

	off := []string{"-c", "agents.enabled=false", "-c", "features.multi_agent_v2=false"}

	assert.Equal(t, off, codex.New().Plain(agent.LaunchInput{RunDir: "/run"}).Args)
	assert.Equal(t, append(off, "--add-dir", "/out/a"), codex.New().Plain(agent.LaunchInput{RunDir: "/run", Write: []string{"/out/a/y.json"}}).Args)
	assert.True(t, codex.New().Profile().ResumeLast, "the runner puts resume <id> after the overrides")
}

func TestPlain_TheAnswerCarriesTheOutputsOnlyWhenTheRunMayNotEdit(t *testing.T) {
	t.Parallel()

	write := []string{"/out/a/y.json"}
	reads := codex.New().Plain(agent.LaunchInput{RunDir: "/run", Write: write})
	edits := codex.New().Plain(agent.LaunchInput{RunDir: "/run", Write: write, Edits: true})

	assert.Equal(t, "/out/a/y.json", reads.AnswerFile)
	assert.Contains(t, reads.PromptEnd, "alone on the last line")
	assert.Empty(t, edits.AnswerFile, "a run that may edit writes the file itself")
	assert.Empty(t, edits.PromptEnd)
}

func TestSandbox_ReturnsThePlainLaunch(t *testing.T) {
	t.Parallel()

	adapter := codex.New()
	write := []string{"/out/a/y.json"}

	assert.Equal(t, adapter.Plain(agent.LaunchInput{RunDir: "/run", Write: write}), adapter.Sandbox(agent.SandboxPlan{}, agent.LaunchInput{RunDir: "/run", Write: write}))
}
