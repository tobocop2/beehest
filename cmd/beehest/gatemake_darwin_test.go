package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec/gitexectest"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/seatbelt"
)

// makeGate runs the shell command in a sandboxed gate under the real Seatbelt enforcer, in a repository whose Makefile has one target, check. It skips
// with its reason when this machine has no Seatbelt or no make behind xcrun.
func makeGate(t *testing.T, command string) (string, int) {
	t.Helper()

	enforcer := seatbelt.New()
	if err := enforcer.Check(); err != nil {
		t.Skipf("no Seatbelt enforcer here: %v", err)
	}

	if err := exec.CommandContext(t.Context(), "xcrun", "-f", "make").Run(); err != nil {
		t.Skipf("xcrun finds no make here: %v", err)
	}

	box := newGateSandbox(sandboxedProject(model.SandboxOn, config.LocalHost), worktree.CloneLock{Repos: t.TempDir()}, nil, gitexectest.Guard())
	folder, err := adapters{}.developerFolder(config.Config{})
	require.NoError(t, err)

	box.Developer = folder
	box.Enforcer = func(string) (sandbox.Enforcer, error) { return enforcer, nil }
	box.Home = func() (string, error) { return t.TempDir(), nil }

	require.NotEmpty(t, box.Developer, "xcrun finds make, so xcode-select names the developer folder")

	dir := repoWithCommit(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Makefile"), []byte("check:\n\t@echo make-ran\n"), 0o600))
	runGit(t, dir, "add", "Makefile")
	runGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "make")

	return cloneOf(box, dir).Run(t.Context(), "p", dir, []string{"sh", "-c", command}, nil, 0)
}

// A sandboxed gate runs make under Seatbelt: the plan opens the developer folder that the engine found at start, so the shim of make finds the real make.
func TestGateSandbox_MakeRunsUnderTheRealEnforcer(t *testing.T) {
	t.Parallel()

	out, code := makeGate(t, "make check")

	assert.Zero(t, code, out)
	assert.Contains(t, out, "make-ran")
	assert.NotContains(t, out, "libxcrun")
}

// The cache of xcrun is a new file in the temporary folder of the command, which is a cold cache: make runs, and the file xcrun_db names exists, has
// content and lies below TMPDIR. Without the env pair xcrun_db is unset, and the check of the file fails. The command names /usr/bin/make, because only the
// shim of Apple asks xcrun. The make of Xcode can be first on PATH, and it writes no cache.
func TestGateSandbox_MakeKeepsTheXcrunCacheInTheTemporaryFolderOfTheCommand(t *testing.T) {
	t.Parallel()

	out, code := makeGate(t, `/usr/bin/make check && test -s "$xcrun_db" && case "$xcrun_db" in "$TMPDIR"/*) ;; *) exit 9 ;; esac`)

	assert.Zero(t, code, out)
	assert.Contains(t, out, "make-ran")
}
