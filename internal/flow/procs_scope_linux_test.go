//go:build linux

package flow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

func TestNewEngine_TheProcessFileStopsAScopeThroughSystemctl(t *testing.T) {
	engine := idleEngine(t, newHarness(t))

	dir := t.TempDir()
	log := filepath.Join(dir, "systemctl.log")
	require.NoError(t, exectest.Write(filepath.Join(dir, "systemctl"), "#!/bin/sh\necho \"$@\" >> "+log+"\n"))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+"/usr/bin:/bin")

	require.NotNil(t, engine.procs.stop)
	require.NoError(t, engine.procs.stop(t.Context(), "beehest-pinned"))

	data, err := os.ReadFile(log) //nolint:gosec // a path the test made
	require.NoError(t, err, "the stop of the engine did not run systemctl")
	assert.Equal(t, "--user kill --kill-whom=all --signal=SIGKILL beehest-pinned.scope", strings.TrimSpace(string(data)))
}
