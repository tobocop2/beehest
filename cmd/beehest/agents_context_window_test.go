package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
)

// claudeAtContext is a fake claude with one turn that holds the given number of context tokens. It then waits the given seconds and ends with a result line.
// The runner reports a context cap only when it stops the CLI while the CLI still runs.
const claudeAtContext = `#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = --version ]; then echo "2.1.330 (Claude Code)"; exit 0; fi
done
cat > /dev/null
echo '{"type":"system","subtype":"init","session_id":"s1"}'
echo '{"type":"assistant","message":{"id":"msg_1","content":[{"type":"text","text":"turn"}],"usage":{"input_tokens":%d}},"parent_tool_use_id":null}'
sleep %d
echo '{"type":"result","subtype":"success","session_id":"s1","result":"done"}'
`

func TestNewAgents_AStepOfAConfigThatSetsNoWindowStopsAtItsShareOf200000Tokens(t *testing.T) {
	t.Parallel()

	cfg, problems := config.LoadFolder(t.TempDir(), map[string]string{}, newAdapters(nil, nil, nil).registry())
	require.Empty(t, problems)

	for name, test := range map[string]struct {
		tokens int
		wait   int
		want   agent.Outcome
	}{
		// A wrong cap must have time to stop the CLI before it ends.
		"one token under half of the window": {99999, 1, agent.OutcomeExited},
		// The right cap ends this wait at once, so only a missing cap takes this long.
		"half of the window": {100000, 30, agent.OutcomeContextCap},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := defaultFolderRig(t)
			require.NoError(t, os.Mkdir(filepath.Join(r.home, ".claude"), 0o700))

			bin := t.TempDir()
			require.NoError(t, exectest.Write(filepath.Join(bin, "claude"), fmt.Sprintf(claudeAtContext, test.tokens, test.wait)))

			built := newAgents(cfg, flow.Options{Env: map[string]string{"PATH": bin + ":/bin:/usr/bin"}}, treeAt(r.work), newAdapters(nil, nil, nil), nil)
			r.f.agents.contextWindow, r.f.agents.env = built.contextWindow, built.env

			req := request()
			req.Resume, req.IdleTimeout, req.MaxContextPercent = "", 0, 50

			result, err := r.f.agents.Run(t.Context(), req)

			require.NoError(t, err)
			assert.Equal(t, test.want, result.Outcome, result.Note)
		})
	}
}
