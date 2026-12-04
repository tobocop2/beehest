package gemini_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/gemini"
)

func TestPlain_WithNoOutputFileAddsNothing(t *testing.T) {
	t.Parallel()

	assert.Equal(t, agent.Launch{}, gemini.New().Plain(t.TempDir(), nil, nil))
}

func TestPlain_OpensTheFolderOfEachOutputFileOnce(t *testing.T) {
	t.Parallel()

	write := []string{"/out/b/one.json", "/out/a/two.json", "/out/b/three.json"}
	want := []string{"--include-directories", "/out/a", "--include-directories", "/out/b"}

	assert.Equal(t, want, gemini.New().Plain(t.TempDir(), write, nil).Args)
}

func TestSandbox_ReturnsThePlainLaunch(t *testing.T) {
	t.Parallel()

	runDir := t.TempDir()
	adapter := gemini.New()
	write := []string{"/out/a/two.json"}

	assert.Equal(t, adapter.Plain(runDir, write, nil), adapter.Sandbox(agent.SandboxPlan{}, runDir, write, nil))
}
