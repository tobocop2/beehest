package host_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/host"
)

func TestThereScript_EndsWithACauseWhenTheCurrentFolderCannotBeEntered(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root enters every folder")
	}

	dir := filepath.Join(t.TempDir(), "login")
	require.NoError(t, os.Mkdir(dir, 0o700))
	t.Cleanup(func() { assert.NoError(t, exectest.ChmodFolder(dir, 0o700)) })

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "sh", "-c", host.ThereScript+`chmod 000 . && there .beehest/drain`)
	cmd.Dir = dir

	out, err := cmd.CombinedOutput()

	exit := &exec.ExitError{}
	require.ErrorAs(t, err, &exit, "the script did not fail: %s", out)
	assert.Equal(t, 3, exit.ExitCode(), "the script did not end: %s", out)
	assert.Contains(t, string(out), "nothing is known about a file in it")
}
