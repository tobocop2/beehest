package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/codex"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
)

// heldSession gives the CLI of each adapter the session sid, in the form that the adapter looks for, and returns the environment of the engine.
type heldSession func(t *testing.T, adapter agent.Adapter, home string) map[string]string

func transcriptOf(t *testing.T, adapter agent.Adapter, home string) map[string]string {
	t.Helper()

	path := adapter.TranscriptPath(home, "/work", "sid")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte("{}\n"), 0o600))

	return nil
}

func rolloutOf(t *testing.T, _ agent.Adapter, home string) map[string]string {
	t.Helper()

	folder := filepath.Join(home, "sessions", "2026", "12", "02")
	require.NoError(t, os.MkdirAll(folder, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "rollout-2026-12-02T21-54-15-sid.jsonl"), []byte("{}\n"), 0o600))

	return nil
}

func exportOf(t *testing.T, _ agent.Adapter, _ string) map[string]string {
	t.Helper()

	bin := t.TempDir()
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 1.19.5; exit 0; fi\nif [ \"$*\" = \"export sid\" ]; then exit 0; fi\nexit 1\n"
	require.NoError(t, exectest.Write(filepath.Join(bin, "opencode"), script))

	return map[string]string{"PATH": bin + ":/bin:/usr/bin"}
}

func TestReplayOf_ACorrectionResumesTheSessionOfEachCLIThatCanResumeIt(t *testing.T) {
	t.Parallel()

	for name, c := range map[model.Agent]struct {
		held    heldSession
		resumed bool
	}{
		claude.Name:   {transcriptOf, true},
		codex.Name:    {rolloutOf, true},
		opencode.Name: {exportOf, true},
		// Gemini keeps a session file by time, so beehest starts a new agent with the reason in its prompt.
		gemini.Name: {transcriptOf, false},
	} {
		t.Run(string(name), func(t *testing.T) {
			t.Parallel()

			home := t.TempDir()
			adapter := newAdapters(nil, nil, nil).agent(name)
			env := c.held(t, adapter, home)
			correction := flow.AgentRequest{Prompt: "brief", Lost: &flow.LostRun{Session: "sid", Note: "the reason, with what to read", Continue: "the reason"}}

			request, resumed := replayOf(context.Background(), env, correction, home, "/work", adapter, agent.PlainAsker)

			assert.Equal(t, c.resumed, resumed)

			if c.resumed {
				assert.Equal(t, "sid", request.Resume)
				assert.Equal(t, "the reason", request.Prompt)
				assert.Contains(t, adapter.Profile().Resume(request.Resume), "sid")
			} else {
				assert.Empty(t, request.Resume)
				assert.Equal(t, "brief\n\nthe reason, with what to read", request.Prompt)
			}
		})
	}
}
