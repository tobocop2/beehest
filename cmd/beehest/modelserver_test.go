package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/beads/beadstest"
)

func TestAdapters_OnlyARunnerOfCodexOrGeminiTakesAModelServer(t *testing.T) {
	t.Parallel()

	registered := newAdapters(beadstest.NewBd(t), nil, nil).registry()
	takes := map[string]bool{"claude": false, "codex": true, "gemini": true, "opencode": false}
	require.Len(t, registered.Agents, len(takes), "a new agent says here whether its runner takes a base_url")

	for agent, accepts := range takes {
		dir := t.TempDir()
		line := fmt.Sprintf("runner(name = \"r\", agent = %q, base_url = \"http://127.0.0.1:4000\")\n", agent)
		require.NoError(t, os.WriteFile(filepath.Join(dir, config.RunnersFileName), []byte(line), 0o600))

		got, err := config.LoadRunners(dir, registered)
		if accepts {
			require.NoError(t, err, agent)
			assert.Equal(t, "http://127.0.0.1:4000", got[0].BaseURL, agent)

			continue
		}

		require.ErrorContains(t, err, "takes no `base_url`. Only a runner of these agents takes one: codex, gemini.", agent)
		assert.Equal(t, agent == "opencode", strings.Contains(err.Error(), "opencode.json"), "%s: %v", agent, err)
	}
}
