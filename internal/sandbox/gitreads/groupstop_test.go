package gitreads

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// underAGroupStop runs body in a copy of the test program whose process group gets a hangup and an interrupt while the program that body starts runs.
func underAGroupStop(t *testing.T, name, answer string, body func(t *testing.T, program string)) {
	t.Helper()

	if folder, copied := exectest.InTestCopy(); copied {
		body(t, filepath.Join(folder, name))

		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	folder := t.TempDir()
	require.NoError(t, exectest.Held(folder, name, answer))

	var out bytes.Buffer

	cmd := exectest.TestCopy(ctx, t.Name(), folder)
	cmd.Stdout, cmd.Stderr = &out, &out

	require.NoError(t, exectest.GroupStop(ctx, cmd, folder), out.String())
	require.Contains(t, out.String(), "--- PASS: "+t.Name())
}

func TestGitExecPath_AHangupOfTheGroupDoesNotEndGit(t *testing.T) {
	t.Parallel()

	underAGroupStop(t, "git", "echo /", func(t *testing.T, program string) {
		t.Helper()

		folder, err := gitExecPath(t.Context(), program, "/usr/bin:/bin")

		require.NoError(t, err)
		assert.Equal(t, "/", folder)
	})
}

func TestGitExecPath_ACancelEndsGit(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	answered := filepath.Join(folder, "answered")
	require.NoError(t, exectest.Held(folder, "git", ": > '"+answered+"'; echo /"))

	_, err := gitExecPath(exectest.CancelOnStart(t.Context(), folder), filepath.Join(folder, "git"), "/usr/bin:/bin")

	require.Error(t, err)
	assert.NoFileExists(t, answered, "the cancel did not end the program")
}
