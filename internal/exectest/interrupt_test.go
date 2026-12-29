package exectest_test

import (
	"os"
	"os/exec"
	"os/signal"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// The test is not parallel: it changes what the whole test process does on SIGINT.
func TestTakeInterrupt_AStandInCanTrapSIGINTAlsoWhenTheTestProcessIgnoresIt(t *testing.T) {
	signal.Ignore(os.Interrupt)
	t.Cleanup(func() { signal.Reset(os.Interrupt) })

	trap := func() string {
		out, err := exec.CommandContext(t.Context(), "sh", "-c", "trap 'echo trapped' INT; kill -INT $$; echo end").Output()
		require.NoError(t, err)

		return string(out)
	}

	require.Equal(t, "end\n", trap(), "a shell that starts with SIGINT ignored cannot trap it")

	exectest.TakeInterrupt()

	assert.Equal(t, "trapped\nend\n", trap())
}
