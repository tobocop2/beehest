package claude_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
)

// attributionOff is the value of the attribution setting that omits the commit trailer, the pull request text and the session link, in the form that every
// Claude Code version reads.
const attributionOff = `{"commit":"","pr":"","sessionUrl":false}`

// attributionSettings is the whole --settings value of a launch that has no output file and no skill.
const attributionSettings = `{"attribution":` + attributionOff + `}`

func TestAttribution_EveryLaunchTurnsOffTheCommitTrailerInItsSettings(t *testing.T) {
	t.Parallel()

	adapter := claude.New(nil)
	launches := map[string]agent.Launch{
		"plain":                       adapter.Plain(agent.LaunchInput{RunDir: "/run"}),
		"plain with an output file":   adapter.Plain(agent.LaunchInput{RunDir: "/run", Write: []string{outputFile}}),
		"sandbox":                     adapter.Sandbox(plan(), agent.LaunchInput{RunDir: "/run"}),
		"sandbox with an output file": adapter.Sandbox(plan(), agent.LaunchInput{RunDir: "/run", Write: []string{outputFile}}),
	}

	for name, launch := range launches {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, settings := settingsOf(t, launch.Args)

			attribution, err := json.Marshal(settings["attribution"])
			require.NoError(t, err)
			assert.JSONEq(t, attributionOff, string(attribution), "the CLI adds its Co-Authored-By trailer unless the settings turn it off")
		})
	}
}
