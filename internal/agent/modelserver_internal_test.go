package agent

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox"
)

func TestWithModelServer_OpensTheOnePortOfAServerOnThisMachine(t *testing.T) {
	t.Parallel()

	closed := confinement{plan: sandbox.Plan{Network: true, Domains: []string{"api.example.org"}}}

	for base, want := range map[string]struct {
		port   int
		direct string
	}{
		"http://127.0.0.1:18791": {18791, "127.0.0.1"},
		"http://localhost/v1":    {80, "localhost"},
		"https://[::1]/v1":       {443, "::1"},
	} {
		got := withModelServer(closed, base)

		assert.Equal(t, []int{want.port}, got.plan.Loopback, base)
		assert.Equal(t, []string{want.direct}, got.plan.Direct, base)
		assert.Equal(t, closed.plan.Domains, got.plan.Domains, base)
	}
}

func TestWithModelServer_OpensNothingForAnyOtherServer(t *testing.T) {
	t.Parallel()

	closed := confinement{plan: sandbox.Plan{}}

	for _, base := range []string{"", "http://gateway.example.org:4000", "http://10.0.0.7:4000", "http://0.0.0.0:4000"} {
		assert.Equal(t, closed, withModelServer(closed, base), base)
	}
}

func TestModelServerProblem_NamesAKeyVariableThatHoldsNoKeyAndNeverTheKey(t *testing.T) {
	t.Parallel()

	takes := Profile{Binary: "codex", ModelServer: func(string, string, string) ([]string, map[string]string) { return nil, nil }}
	spec := Spec{Runner: model.Runner{Name: "local", BaseURL: "http://127.0.0.1:1", APIKeyEnv: "MODEL_KEY"}}

	for _, env := range []map[string]string{nil, {"MODEL_KEY": ""}, {"MODEL_KEY": "short"}} {
		spec.Env = env
		got := modelServerProblem(spec, takes)

		assert.Contains(t, got, "MODEL_KEY")
		assert.NotContains(t, got, "short,")
	}

	spec.Env = map[string]string{"MODEL_KEY": "long-enough-key"}
	assert.Empty(t, modelServerProblem(spec, takes))
	assert.Contains(t, modelServerProblem(spec, Profile{Binary: "other"}), "Remove base_url from runner local")
	assert.Empty(t, modelServerProblem(Spec{}, Profile{}))
}

// serves is an adapter whose CLI takes the address of a model server.
type serves struct{ Adapter }

func (serves) Profile() Profile {
	return Profile{ModelServer: func(base, _, _ string) ([]string, map[string]string) {
		return []string{"--server"}, map[string]string{"SERVER_ADDRESS": base}
	}}
}

func TestAtModelServer_KeepsTheVariablesOfTheLaunchAndWinsOverOneOfTheSameName(t *testing.T) {
	t.Parallel()

	spec := Spec{Adapter: serves{}, Runner: model.Runner{BaseURL: "http://127.0.0.1:1"}}
	launch := Launch{Args: []string{"--own"}, Env: map[string]string{"SERVER_ADDRESS": "http://elsewhere.example.org", "KEPT": "yes"}}

	got := atModelServer(spec, launch)

	assert.Equal(t, []string{"--own", "--server"}, got.Args)
	assert.Equal(t, map[string]string{"SERVER_ADDRESS": "http://127.0.0.1:1", "KEPT": "yes"}, got.Env)
	assert.Equal(t, "http://elsewhere.example.org", launch.Env["SERVER_ADDRESS"], "the launch of the caller does not change")
}

func TestServerSettingsProblem_AsksTheAdapterOnlyForARunnerWithAModelServerAndAFolder(t *testing.T) {
	t.Parallel()

	var asked []string

	refuses := Profile{ServerSettings: func(folder string) string {
		asked = append(asked, folder)

		return "Set the method."
	}}
	runner := model.Runner{Name: "local", BaseURL: "http://127.0.0.1:1"}
	folder := t.TempDir()

	assert.Equal(t, "runner local: a step with no sandbox does not start. Set the method.", ServerSettingsProblem(refuses, runner, folder))
	assert.Empty(t, ServerSettingsProblem(refuses, model.Runner{Name: "hosted"}, folder))
	assert.Empty(t, ServerSettingsProblem(refuses, runner, filepath.Join(folder, "absent")), "the start of the step refuses a folder that is not there")
	assert.Empty(t, ServerSettingsProblem(Profile{}, runner, folder))
	assert.Empty(t, ServerSettingsProblem(Profile{ServerSettings: func(string) string { return "" }}, runner, folder))
	assert.Equal(t, []string{folder}, asked)
}
