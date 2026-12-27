package opencode_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/opencode"
)

func TestLaunch_AWorkFolderReachedThroughALinkIsOpenInBothSpellings(t *testing.T) {
	t.Parallel()

	real, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	link := filepath.Join(real, "link")
	require.NoError(t, os.Symlink(t.TempDir(), link))

	adapter := opencode.New()
	in := agent.LaunchInput{RunDir: "/run", Dir: link, Edits: true, Subagents: true}

	want := `{"permission":{"external_directory":{"` + link + `/*":"allow"}},"plugin":["file:///run/limits"]}`
	assert.JSONEq(t, want, adapter.Plain(in).Env["OPENCODE_CONFIG_CONTENT"])
	assert.JSONEq(t, want, adapter.Sandbox(agent.SandboxPlan{Temp: "/state/temp"}, in).Env["OPENCODE_CONFIG_CONTENT"])

	in.Dir = real
	assert.NotContains(t, adapter.Plain(in).Env["OPENCODE_CONFIG_CONTENT"], "external_directory", "a folder with no link in its path adds nothing")
}

func TestSandbox_OpenCodeTakesTheLoginFolderAsTheHomeFolder(t *testing.T) {
	t.Parallel()

	env := opencode.New().Sandbox(agent.SandboxPlan{Temp: "/state/temp"}, agent.LaunchInput{}).Env

	assert.Equal(t, "/state/temp/login", env["OPENCODE_TEST_HOME"])
	assert.NotContains(t, env, "HOME")
}
