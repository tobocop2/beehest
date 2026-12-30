package main

import (
	"encoding/json"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// unnamedLimit ends a step that does not reach the model, which OpenCode leaves with no line.
const unnamedLimit = 90 * time.Second

// agentModelConfig returns the config of providerConfig with its model on the agent build, and no model at the top.
func agentModelConfig(t *testing.T, url string) []byte {
	t.Helper()

	var settings map[string]any
	require.NoError(t, json.Unmarshal(providerConfig(t, url, nil), &settings))
	delete(settings, "model")
	settings["agent"] = map[string]any{"build": map[string]any{"model": "fake/fake-model"}}

	raw, err := json.Marshal(settings)
	require.NoError(t, err)

	return raw
}

func TestRealOpenCode_AConfinedStepThatNamesNoModelReachesTheModelOfTheConfig(t *testing.T) {
	t.Parallel()
	requireOpenCode(t)

	configs := map[string]func(*testing.T, string) []byte{
		"the model of the config": func(t *testing.T, url string) []byte {
			t.Helper()

			return providerConfig(t, url, nil)
		},
		"the model of the agent":  agentModelConfig,
	}

	for name, config := range configs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			program := lookOpenCode(t)
			rig := openCodeRig(t, program)
			scripted := newScriptedModel(t, []modelStep{{say: "done"}})
			req := openCodeRequest(&model.Sandbox{Network: []string{"127.0.0.1"}})
			req.Model, req.Timeout, req.IdleTimeout = "", unnamedLimit, unnamedLimit

			got := runOpenCodeRequest(t, rig, scripted, config(t, scripted.url()), req)

			require.Equal(t, agent.OutcomeExited, got.result.Outcome, got.describe())
			assert.NotEmpty(t, got.requests, "the model of the config gets the prompt\n"+got.describe())
		})
	}
}

// lookOpenCode returns the path of the opencode on PATH.
func lookOpenCode(t *testing.T) string {
	t.Helper()

	program, err := exec.LookPath("opencode")
	require.NoError(t, err)

	return program
}
