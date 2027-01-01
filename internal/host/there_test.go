package host_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
)

func TestThereScript_EndsWithACauseWhenTheCurrentFolderCannotBeEntered(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root enters every folder")
	}

	dir := filepath.Join(t.TempDir(), "login")
	require.NoError(t, os.Mkdir(dir, 0o700))
	t.Cleanup(func() { assert.NoError(t, os.Chmod(dir, 0o700)) }) //nolint:gosec // a folder needs the execute bit

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "sh", "-c", host.ThereScript+`chmod 000 . && there .beehest/drain`) //nolint:gosec // the script under test
	cmd.Dir = dir

	out, err := cmd.CombinedOutput()

	exit := &exec.ExitError{}
	require.True(t, errors.As(err, &exit), "the script did not fail: %v %s", err, out)
	assert.Equal(t, 3, exit.ExitCode(), "the script did not end: %s", out)
	assert.Contains(t, string(out), "nothing is known about a file in it")
}
