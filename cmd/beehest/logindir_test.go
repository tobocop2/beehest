package main

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/codex"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// The deny list of a sandboxed step closes the login. Each row is the whole difference to the engine list, as a path below the home folder.
func TestSandboxPlan_EachAgentDeniesItsLoginFolderAndNothingElseOfItsConfigFolder(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		adapter           agent.Adapter
		configDir, denied string
	}{
		"claude":                    {claude.New(nil), "~/claude-work", "claude-work"},
		"codex":                     {codex.New(), "~/.codex", ".codex"},
		"opencode":                  {opencode.New(), "~/.local/share", ".local/share"},
		"gemini in the home folder": {gemini.New(""), "~", ".gemini"},
		"gemini in another folder":  {gemini.New(""), "~/gemini-work", "gemini-work/.gemini"},
		"gemini with no config_dir": {gemini.New(""), "", ".gemini"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newSandboxRig(t)
			r.f.agents.adapter = func(model.Agent) agent.Adapter { return tc.adapter }
			folder, note := r.f.agents.configFolder(model.Runner{Name: "main", ConfigDir: tc.configDir}, tc.adapter)
			require.Empty(t, note)

			plan := r.f.agents.readPlan("p", r.home, loginDir(tc.adapter, folder), r.work)

			want := slices.Sorted(slices.Values(append(homeCredentials(r.home), filepath.Join(r.home, tc.denied))))
			assert.Equal(t, slices.Compact(want), plan.Deny)
		})
	}
}

func TestSandboxPlan_AGeminiStepWithItsLoginInTheHomeFolderStartsWithAnOutputFile(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)
	r.f.agents.runners = []model.Runner{{Name: "main", Agent: gemini.Name, ConfigDir: "~"}}
	r.f.agents.adapter = func(model.Agent) agent.Adapter { return gemini.New("") }
	r.f.agents.enforcer = func(string) (sandbox.Enforcer, error) { return startsPlain{}, nil }

	file := filepath.Join(r.home, ".local", "state", "beehest", "outputs", "7.review", "output.json")
	r.touch(t, file)

	req := request()
	req.Resume, req.NoEdits = "", true
	req.Sandbox, req.OutputFile, req.Outputs = &model.Sandbox{}, file, []string{"verdict"}

	got, err := r.f.agents.Run(t.Context(), req)

	require.ErrorIs(t, err, errNoSession, "the step started: the fake output is no Gemini stream, so it names no session")
	require.NotEqual(t, agent.OutcomeNotStarted, got.Outcome, got.Note)
	require.NotNil(t, r.f.spec.Sandbox)
	assert.Contains(t, r.f.spec.Sandbox.Deny, filepath.Join(r.home, ".gemini"))
	assert.NotContains(t, r.f.spec.Sandbox.Deny, r.home)
	assert.Equal(t, []string{file}, r.f.spec.Write)

	req.OutputFile = filepath.Join(r.home, ".gemini", "output.json")
	got, err = r.f.agents.Run(t.Context(), req)

	require.NoError(t, err)
	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "overlaps the credential path "+filepath.Join(r.home, ".gemini"))
}

func TestLoginDir_AnAgentWithNoAdapterAndARunnerWithNoFolderKeepTheFolderAsItIs(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "/login", loginDir(nil, "/login"))
	assert.Empty(t, loginDir(gemini.New(""), ""))
}
