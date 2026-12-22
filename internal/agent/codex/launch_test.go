package codex_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/codex"
)

func TestPlain_WithNoOutputFileAddsNothing(t *testing.T) {
	t.Parallel()

	assert.Equal(t, agent.Launch{}, codex.New().Plain(agent.LaunchInput{RunDir: "/run", Skills: []string{"/skill"}}))
}

func TestPlain_OpensTheFolderOfEachOutputFileOnce(t *testing.T) {
	t.Parallel()

	launch := codex.New().Plain(agent.LaunchInput{RunDir: "/run", Write: []string{"/out/b/x.json", "/out/a/y.json", "/out/b/z.json"}})

	assert.Equal(t, []string{"--add-dir", "/out/a", "--add-dir", "/out/b"}, launch.Args)
	assert.Empty(t, launch.Env)
	assert.Empty(t, launch.Files)
}

func TestSandbox_ReturnsThePlainLaunch(t *testing.T) {
	t.Parallel()

	adapter := codex.New()
	write := []string{"/out/a/y.json"}

	assert.Equal(t, adapter.Plain(agent.LaunchInput{RunDir: "/run", Write: write}), adapter.Sandbox(agent.SandboxPlan{}, agent.LaunchInput{RunDir: "/run", Write: write}))
}
