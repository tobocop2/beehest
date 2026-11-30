package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox"
)

func TestOwnGate_TheGateCommandRunsUnderTheEnforcerOfTheSandbox(t *testing.T) { //nolint:paralleltest // t.Setenv changes TMPDIR for the process
	projects := sandboxedProject(model.SandboxOn, config.LocalHost)
	found := projects["p"]
	found.Forge = forgegithub.Name
	found.Host = nil
	projects["p"] = found

	table := newAdapters(nil, stateFolder(t.TempDir()), nil)
	table.forges = map[model.ForgeName]forgeAdapter{forgegithub.Name: {build: ownForgeBuild}}

	own, err := ownGateOf(config.Config{Projects: projects}, flow.Options{StateDir: t.TempDir()}, table, "p")
	require.NoError(t, err)

	ownTemp(t)

	fake := &fakeEnforcer{}
	own.gate.programs.sandbox.enforcer = func(string) (sandbox.Enforcer, error) { return fake, nil }

	repos := own.gate.programs.sandbox.clones.repos
	clone := filepath.Join(repos, "p")
	require.NoError(t, os.MkdirAll(clone, 0o750))
	runGit(t, clone, "init", "-q", "-b", "main")
	commitIn(t, clone, "start")

	out, code := own.gate.shellFor("p")(t.Context(), clone, "true")

	require.Zero(t, code, out)
	assert.Equal(t, []string{"sh", "-c", "true"}, fake.argv, "the own gate runs its command under the enforcer of the sandbox")
	assert.Contains(t, out, "sandbox fake plan: {")
}
