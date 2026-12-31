//go:build !linux

package flow

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// Outside Linux the start time comes from ps, which can hang.
func TestGroups_AKillEndsWhenPsDoesNotAnswer(t *testing.T) {
	g := newGroups(t)
	pid := startSleeper(t)
	require.NoError(t, g.add(t.Context(), &attempt{id: "a"}, pid, ""))

	bin := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "ps"), "#!/bin/sh\nexec /bin/sleep 60\n"))
	t.Setenv("PATH", bin)

	ended := inBackground(func() {
		_, err := g.killAll(t.Context())
		assert.NoError(t, err)
	})

	select {
	case <-ended:
	case <-time.After(soonBound):
		require.Fail(t, "the stop of the engine waits for a ps that hangs")
	}

	requireStayAlive(t, "nothing proves the group while ps gives no start time", pid)
	require.Len(t, g.rows, 1, "the record of a process that nothing proves stays")
	assert.Nil(t, g.rows[0].attempt)
}
