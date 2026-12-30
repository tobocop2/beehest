package cli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHelp_SaysThatAnIgnoredSignalStaysIgnored(t *testing.T) {
	t.Parallel()

	for command, sentence := range map[string]string{
		"run":    "A SIGINT or SIGHUP that was ignored when beehest started, as under nohup or with & in a script, stays ignored: send SIGTERM to stop the command.",
		"serve":  "A SIGINT or SIGHUP that was ignored when beehest started, as under nohup or with & in a script, stays ignored: send SIGTERM to stop the engine.",
		"status": "If SIGINT was ignored when beehest started, send SIGTERM to leave the view.",
	} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()

			code, stdout, stderr := newRig(t).execute(t.Context(), command, "--help")

			require.Equal(t, 0, code, stderr)
			assert.Contains(t, stdout, sentence)
		})
	}
}
