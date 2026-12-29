package agent_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/codex"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/model"
)

func TestSandboxRefusal_NamesWhatStopsARunForItsSandbox(t *testing.T) {
	t.Parallel()

	server := model.Runner{Name: "g", BaseURL: "http://127.0.0.1:4000"}
	cases := map[string]struct {
		spec    agent.Spec
		adapter agent.Adapter
		want    string
	}{
		"an agent with no sandbox":              {agent.Spec{Sandbox: &agent.SandboxPlan{}}, codex.New(), "codex has no sandbox"},
		"an agent with no sandbox and none set": {agent.Spec{}, codex.New(), ""},
		"a model server that needs the sandbox": {agent.Spec{Runner: server}, gemini.New("/none"), "a gemini runner with base_url needs the sandbox"},
		"a model server and no need of one":     {agent.Spec{Runner: server}, codex.New(), ""},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := agent.SandboxRefusal(c.spec, c.adapter.Profile(), "linux")

			if c.want == "" {
				assert.Empty(t, got)
			} else {
				assert.Contains(t, got, c.want)
			}
		})
	}
}
