package opencode_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// printsItsConfig is the line of a fake OpenCode 1.x that answers "debug config" with the opencode.json that the runner seeded.
const printsItsConfig = "if [ \"$1 $2\" = \"debug config\" ]; then cat \"$XDG_CONFIG_HOME/opencode/opencode.json\"; exit 0; fi\n"

// writeConfig writes the opencode.json of the folder of a runner.
func writeConfig(t *testing.T, runnerFolder, text string) {
	t.Helper()

	path := filepath.Join(runnerFolder, "opencode", "opencode.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

// answering returns the URL of a server on a loopback port that answers every request.
func answering(t *testing.T) string {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(server.Close)

	return server.URL
}

func TestRun_AConfinedOneXStepReachesTheProviderOnThisMachineAndNoOtherPort(t *testing.T) {
	t.Parallel()

	enforcer := machineEnforcer(t)
	provider, other := answering(t), answering(t)
	answer := absolute(t, "testdata/ok.jsonl")
	script := "#!/bin/sh\n" + answersVersion("1.19.5") + printsItsConfig + "cat > /dev/null\n" +
		"for url in '" + provider + "' '" + other + "'; do\n" +
		"if curl -fsS \"$url\" > /dev/null 2>&1; then echo \"open $url\" >&2; else echo \"closed $url\" >&2; fi\ndone\n" +
		"cat '" + answer + "'\n"
	result := scriptedRun(t, script, func(s *agent.Spec) {
		s.Sandbox = &agent.SandboxPlan{Work: s.Dir, Temp: t.TempDir(), Read: []string{answer}}
		s.Enforcer, s.Model = enforcer, "local/m"
		ownLogin(t, s)
		writeConfig(t, s.Runner.ConfigDir, `{"provider":{"local":{"options":{"baseURL":"`+provider+`/v1"}}}}`)
	})

	require.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)
	assert.Contains(t, result.Stderr, "open "+provider+"\n", "the step reaches the model server of its provider")
	assert.Contains(t, result.Stderr, "closed "+other+"\n", "every other port of the machine stays closed")
}

func TestRun_AConfinedOneXStepGetsThePortOfTheProviderOfItsModel(t *testing.T) {
	t.Parallel()

	const local, remote = `{"options":{"baseURL":"http://127.0.0.1:4101/v1"}}`, `{"options":{"baseURL":"https://provider.test/v1"}}`

	for name, tc := range map[string]struct {
		config, model string
		want          []int
	}{
		"the model of the step":        {`{"model":"b/m","provider":{"a":` + local + `,"b":` + remote + `}}`, "a/m", []int{4101}},
		"the model of the config":      {`{"model":"a/m","provider":{"a":` + local + `,"b":` + remote + `}}`, "", []int{4101}},
		"the model of the agent":       {`{"model":"b/m","agent":{"build":{"model":"a/m"}},"provider":{"a":` + local + `,"b":` + remote + `}}`, "", []int{4101}},
		"the model of another agent":   {`{"model":"b/m","agent":{"plan":{"model":"a/m"}},"provider":{"a":` + local + `,"b":` + remote + `}}`, "", nil},
		"the default agent":            {`{"model":"b/m","default_agent":"own","agent":{"own":{"model":"a/m"}},"provider":{"a":` + local + `,"b":` + remote + `}}`, "", []int{4101}},
		"build off runs plan":          {`{"model":"b/m","agent":{"build":{"disable":true,"model":"b/m"},"plan":{"model":"a/m"}},"provider":{"a":` + local + `,"b":` + remote + `}}`, "", []int{4101}},
		"plan before an own agent":     {`{"agent":{"build":{"disable":true},"plan":{"model":"a/m"},"own":{"model":"b/m"}},"provider":{"a":` + local + `,"b":` + remote + `}}`, "", []int{4101}},
		"plan that no config names":    {`{"model":"a/m","agent":{"build":{"disable":true}},"provider":{"a":` + local + `}}`, "", []int{4101}},
		"build hidden runs plan":       {`{"model":"b/m","agent":{"build":{"hidden":true,"model":"a/m"},"plan":{"model":"b/m"}},"provider":{"a":` + local + `,"b":` + remote + `}}`, "", nil},
		"build a subagent runs plan":   {`{"model":"b/m","agent":{"build":{"mode":"subagent"},"plan":{"model":"a/m"}},"provider":{"a":` + local + `,"b":` + remote + `}}`, "", []int{4101}},
		"plan as the default agent":    {`{"model":"a/m","default_agent":"plan","provider":{"a":` + local + `}}`, "", []int{4101}},
		"only an own agent":            {`{"model":"b/m","agent":{"build":{"disable":true},"plan":{"disable":true},"own":{"model":"a/m"},"helper":{"mode":"subagent","model":"b/m"}},"provider":{"a":` + local + `,"b":` + remote + `}}`, "", []int{4101}},
		"own agents with one model":    {`{"model":"a/m","agent":{"build":{"disable":true},"plan":{"disable":true},"own":{},"other":{"model":"a/m"}},"provider":{"a":` + local + `}}`, "", []int{4101}},
		"the step needs no agent":      {`{"default_agent":"gone","provider":{"a":` + local + `}}`, "a/m", []int{4101}},
		"the step wins over the agent": {`{"agent":{"build":{"model":"a/m"}},"provider":{"a":` + local + `,"b":` + remote + `}}`, "b/m", nil},
		"the name localhost":           {`{"provider":{"a":{"options":{"baseURL":"http://localhost:4102"}}}}`, "a/m", []int{4102}},
		"a model name with a slash":    {`{"provider":{"a":{"models":{"org/m":{"provider":{"api":"http://127.0.0.1:4103/v1"}}}}}}`, "a/org/m", []int{4103}},
		"the api of the provider":      {`{"provider":{"a":{"api":"http://127.0.0.1:4104/v1"}}}`, "a/m", []int{4104}},
		"the options win over the api": {`{"provider":{"a":{"api":"http://127.0.0.1:4104/v1","options":{"baseURL":"http://127.0.0.1:4105/v1"}}}}`, "a/m", []int{4105}},
		"a provider on another host":   {`{"provider":{"a":` + local + `,"b":` + remote + `}}`, "b/m", nil},
		"a provider with no config":    {`{"provider":{"a":` + local + `}}`, "openai/m", nil},
		"no model":                     {`{"provider":{"a":` + local + `}}`, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			enforcer := &passEnforcer{plans: map[string]sandbox.Plan{}}
			script := "#!/bin/sh\n" + answersVersion("1.19.5") + printsItsConfig + "cat > /dev/null\ncat '" + absolute(t, "testdata/ok.jsonl") + "'\n"
			result := scriptedRun(t, script, func(s *agent.Spec) {
				s.Sandbox = &agent.SandboxPlan{Work: s.Dir, Temp: t.TempDir(), Network: []string{"named.test"}}
				s.Enforcer, s.Model = enforcer, tc.model
				ownLogin(t, s)
				writeConfig(t, s.Runner.ConfigDir, tc.config)
			})

			require.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)
			assert.Empty(t, result.Note)
			assert.Equal(t, tc.want, enforcer.plans["run"].Loopback)
			assert.Equal(t, []string{"named.test"}, enforcer.plans["run"].Domains, "the question adds no domain")
			assert.False(t, enforcer.plans["debug"].Network, "the question runs with no network")
			assert.True(t, enforcer.plans["debug"].CloseNetwork)
			assert.Empty(t, enforcer.plans["debug"].Loopback)
		})
	}
}

func TestRun_AConfinedOneXStepWhoseAgentIsInDoubtOpensNoPortAndNamesTheFix(t *testing.T) {
	t.Parallel()

	const (
		providers = `,"provider":{"a":{"options":{"baseURL":"http://127.0.0.1:4101/v1"}},"b":{"options":{"baseURL":"http://127.0.0.1:4102/v1"}}}}`
		noDefault = "the default agent of the OpenCode config is off, hidden, a subagent or missing. Correct the agent or default_agent in that config"
		noPick    = "the OpenCode config turns the agents build and plan off or hides them, and its other agents name no model in common. Name the model in the step, or set default_agent in that config"
	)

	for name, tc := range map[string]struct{ config, want string }{
		"the default agent is off":        {`{"default_agent":"own-name","agent":{"own-name":{"disable":true,"model":"a/m"}}`, noDefault},
		"the default agent is hidden":     {`{"default_agent":"own-name","agent":{"own-name":{"hidden":true,"model":"a/m"}}`, noDefault},
		"the default agent is a subagent": {`{"default_agent":"own-name","agent":{"own-name":{"mode":"subagent","model":"a/m"}}`, noDefault},
		"the default agent is missing":    {`{"model":"a/m","default_agent":"own-name"`, noDefault},
		"two own agents, two models":      {`{"agent":{"build":{"disable":true},"plan":{"hidden":true},"own-name":{"model":"a/m"},"other":{"model":"b/m"}}`, noPick},
		"no agent is left":                {`{"model":"a/m","agent":{"build":{"disable":true},"plan":{"disable":true}}`, noPick},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			enforcer := &passEnforcer{plans: map[string]sandbox.Plan{}}
			script := "#!/bin/sh\n" + answersVersion("1.19.5") + printsItsConfig + "cat > /dev/null\ncat '" + absolute(t, "testdata/ok.jsonl") + "'\n"
			result := scriptedRun(t, script, func(s *agent.Spec) {
				s.Sandbox = &agent.SandboxPlan{Work: s.Dir, Temp: t.TempDir()}
				s.Enforcer = enforcer
				ownLogin(t, s)
				writeConfig(t, s.Runner.ConfigDir, tc.config+providers)
			})

			require.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)
			assert.Empty(t, enforcer.plans["run"].Loopback)
			assert.Equal(t, "beehest could not read the provider of the model from the CLI, so the sandbox opens no port of this machine to the step: "+tc.want+".", result.Note)
		})
	}
}

func TestRun_AConfinedOneXStepWhoseConfigCannotBeReadStartsWithNoPortAndSaysSo(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ answer, want string }{
		"a call that fails and prints the config": {"echo '{\"apiKey\":\"key-of-the-owner\"}' >&2; exit 3", "debug config: exit status 3"},
		"an answer that is no JSON":               {"echo key-of-the-owner; exit 0", "opencode debug config"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			enforcer := &passEnforcer{plans: map[string]sandbox.Plan{}}
			script := "#!/bin/sh\n" + answersVersion("1.19.5") + "if [ \"$1\" = debug ]; then " + tc.answer + "; fi\ncat > /dev/null\ncat '" + absolute(t, "testdata/ok.jsonl") + "'\n"
			result := scriptedRun(t, script, func(s *agent.Spec) {
				s.Sandbox = &agent.SandboxPlan{Work: s.Dir, Temp: t.TempDir()}
				s.Enforcer = enforcer
				ownLogin(t, s)
			})

			require.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)
			assert.Contains(t, result.Note, "could not read the provider of the model")
			assert.Contains(t, result.Note, tc.want)
			assert.Contains(t, result.Note, "Run the command by hand to see what it prints.")
			assert.NotContains(t, result.Note, "key-of-the-owner", "the note is stored, so it holds no text of the config")
			assert.Empty(t, enforcer.plans["run"].Loopback)
		})
	}
}

func TestRun_AConfinedOneXStepWithAProviderPortThatIsNoPortDoesNotStartAndNamesTheAddress(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ base, want string }{
		"text in the user part": {"http://user:made-up@127.0.0.1:0/v1", `"http://127.0.0.1:0"`},
		"text in the query":     {"http://127.0.0.1:70000/v1?name=made-up", `"http://127.0.0.1:70000"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			enforcer := &passEnforcer{plans: map[string]sandbox.Plan{}}
			script := "#!/bin/sh\n" + answersVersion("1.19.5") + printsItsConfig + "cat > /dev/null\n"
			result := scriptedRun(t, script, func(s *agent.Spec) {
				s.Sandbox = &agent.SandboxPlan{Work: s.Dir, Temp: t.TempDir()}
				s.Enforcer, s.Model = enforcer, "a/m"
				ownLogin(t, s)
				writeConfig(t, s.Runner.ConfigDir, `{"provider":{"a":{"options":{"baseURL":"`+tc.base+`"}}}}`)
			})

			assert.Equal(t, agent.OutcomeNotStarted, result.Outcome)
			assert.Contains(t, result.Note, tc.want)
			assert.NotContains(t, result.Note, "made-up")
			assert.NotContains(t, enforcer.plans, "run")
		})
	}
}

func TestRun_AConfinedOneXStepWhoseLoginCannotBeCopiedAsksNothing(t *testing.T) {
	t.Parallel()

	enforcer := &passEnforcer{plans: map[string]sandbox.Plan{}}
	result := scriptedRun(t, "#!/bin/sh\n"+answersVersion("1.19.5"), func(s *agent.Spec) {
		s.Sandbox = &agent.SandboxPlan{Work: s.Dir, Temp: t.TempDir()}
		s.Enforcer = enforcer
		ownLogin(t, s)
		require.NoError(t, os.MkdirAll(filepath.Join(s.Runner.ConfigDir, "opencode", "auth.json"), 0o700))
	})

	assert.Equal(t, agent.OutcomeNotStarted, result.Outcome)
	assert.Contains(t, result.Note, "copy opencode/auth.json of the login folder of the runner")
	assert.NotContains(t, enforcer.plans, "debug")
}

// onlyVersion is an enforcer that starts the version call and refuses every other call.
type onlyVersion struct{ *passEnforcer }

var errRefused = errors.New("the enforcer refuses this call")

func (e onlyVersion) Start(ctx context.Context, plan sandbox.Plan, port int, cmd sandbox.Command) (*exec.Cmd, error) {
	if !strings.HasPrefix(cmd.Argv[1], "--version") {
		return nil, errRefused
	}

	return e.passEnforcer.Start(ctx, plan, port, cmd)
}

func TestRun_AConfinedOneXStepThatTheEnforcerRefusesKeepsBothReasons(t *testing.T) {
	t.Parallel()

	result := scriptedRun(t, "#!/bin/sh\n"+answersVersion("1.19.5"), func(s *agent.Spec) {
		s.Sandbox = &agent.SandboxPlan{Work: s.Dir, Temp: t.TempDir()}
		s.Enforcer = onlyVersion{&passEnforcer{plans: map[string]sandbox.Plan{}}}
		ownLogin(t, s)
	})

	assert.Equal(t, agent.OutcomeNotStarted, result.Outcome)
	assert.Contains(t, result.Note, errRefused.Error())
	assert.Contains(t, result.Note, "could not read the provider of the model")
}
