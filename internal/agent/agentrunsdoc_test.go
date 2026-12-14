package agent_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/codex"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/agent/opencode"
)

// The sentences of docs/design/agent-runs.md that say what a step with a sandbox does, in lower case.
const (
	docRefused  = "a step with a sandbox does not start"
	docConfined = "a step with a sandbox runs the whole cli under the enforcer of the project"
)

// docText returns the part of docs/design/agent-runs.md after the first start, up to the next end.
func docText(t *testing.T, start, end string) string {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "design", "agent-runs.md"))
	require.NoError(t, err)

	_, after, found := strings.Cut(string(raw), start)
	require.True(t, found, "the doc holds %q", start)

	part, _, found := strings.Cut(after, end)
	require.True(t, found, "the doc holds %q after %q", end, start)

	return part
}

// The runner decides what a sandboxed step of each adapter does, and the doc has to say the same.
func TestRunner_TheAgentRunsDocSaysWhatASandboxedStepOfEachAdapterDoes(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	// The list of adapters names, in one sentence, those whose whole process runs under the enforcer.
	listed := docText(t, "Each other agent is its own package.", "have no sandbox form for the plan, so the runner starts the whole process under the enforcer")

	for _, row := range []struct {
		name, binary, version string
		adapter               agent.Adapter
		// section says whether the doc has a section of limits for the adapter.
		section bool
	}{
		{"Claude", "claude", "2.1.330", claude.New(nil), false},
		{"Codex", "codex", "0.173.0", codex.New(), true},
		{"Gemini", "gemini", "0.72.0", gemini.New(), true},
		{"OpenCode", "opencode", "1.19.5", opencode.New(), true},
	} {
		t.Run(row.name, func(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
			f := newFixture(t, row.binary, claude.Name, "")
			require.NoError(t, os.Mkdir(filepath.Join(f.config, "opencode"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(f.config, "opencode", "opencode.json"), []byte("provider of the runner"), 0o600))

			enforcer := &startingEnforcer{}
			f.spec.Adapter = row.adapter
			f.spec.Sandbox = &agent.SandboxPlan{Work: f.work}

			// As cmd/beehest does: a run gets an enforcer when its CLI has no sandbox of its own, or needs an outer layer on this system.
			const goos = "darwin"
			if p := row.adapter.Profile(); p.OuterOS == "" || p.OuterOS == goos {
				f.spec.Enforcer = enforcer
			}

			got := agent.Runner{OS: goos, Version: seen(row.version)}.Run(context.Background(), f.spec)

			refused := got.Outcome == agent.OutcomeNotStarted
			underEnforcer := len(enforcer.calls) > 0

			if refused {
				require.Contains(t, got.Note, "has no sandbox", "the run stopped for another reason than the sandbox")
			}

			assert.Equal(t, underEnforcer, strings.Contains(listed, row.name), "the list of adapters names the adapters that run under the enforcer")

			if !row.section {
				return
			}

			section := strings.ToLower(docText(t, "### The "+row.name+" adapter and its limits", "\n### "))
			assert.Equal(t, refused, strings.Contains(section, docRefused), "the limits of %s and %q", row.name, docRefused)
			assert.Equal(t, underEnforcer, strings.Contains(section, docConfined), "the limits of %s and %q", row.name, docConfined)

			if row.name == "OpenCode" {
				assert.Equal(t, "provider of the runner", enforcer.configSeen, "the confined step reads the config file of the runner")
				assert.Contains(t, section, "`opencode/opencode.json`", "the limits of %s name the config file that a confined step reads", row.name)
			}
		})
	}
}
