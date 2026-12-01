package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// envGit puts a fake git first on PATH. A call appends one line to the file that the function returns: the repository, the prompt setting and the transport
// allow list as the call sees them.
func envGit(t *testing.T) string {
	t.Helper()

	bin := t.TempDir()
	log := filepath.Join(bin, "calls")
	script := "#!/bin/sh\necho \"dir=${GIT_DIR-unset} prompt=${GIT_TERMINAL_PROMPT-unset} allow=${GIT_ALLOW_PROTOCOL-unset}\" >> " + log + "\n"
	require.NoError(t, exectest.Write(filepath.Join(bin, "git"), script))
	t.Setenv("PATH", strings.Join([]string{bin, "/usr/bin", "/bin"}, string(os.PathListSeparator)))

	return log
}

func envCalls(t *testing.T, log string) []string {
	t.Helper()

	data, err := os.ReadFile(log) //nolint:gosec // a file of this test
	require.NoError(t, err)

	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func TestWorktrees_TheCallToTheRemoteOfAProjectWithNoCredentialsRunsAsTheOwnerWithNoPasswordPrompt(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	log := envGit(t)

	out := clonesOf(worktrees{}).Reach("q", t.TempDir(), "ssh://git@example.test/o/r.git").Run(t.Context(), []string{"fetch"})

	require.Equal(t, 0, out.ExitCode)
	assert.Equal(t, []string{"dir=unset prompt=0 allow=unset"}, envCalls(t, log))
}

func TestPulls_ThePushOfAProjectWithNoCredentialsRunsAsTheOwnerInThePushRepositoryWithNoPasswordPrompt(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	log := envGit(t)
	dir := t.TempDir()

	out := pushing(pulls{}).Writer("q", dir, "ssh://git@example.test/o/r.git").Run(t.Context(), []string{"push"})

	require.Equal(t, 0, out.ExitCode)
	assert.Equal(t, []string{"dir=" + dir + " prompt=0 allow=unset"}, envCalls(t, log))
}
