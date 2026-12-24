package skypilot

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runSetup runs the set-up script of a launch with bash, as SkyPilot does, over a real clone. It returns the folder of the clone and the exit code.
func runSetup(t *testing.T, command string, maxRun time.Duration) (string, int) {
	t.Helper()

	origin, home := t.TempDir(), t.TempDir()
	own := []string{"HOME=" + home, "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.test", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.test"}

	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"commit", "-q", "--allow-empty", "-m", "one"}} {
		git := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // fixed words of the test
		git.Dir = origin
		git.Env = append(git.Environ(), own...)
		out, err := git.CombinedOutput()
		require.NoError(t, err, string(out))
	}

	cfg := hostConfig(nil)
	cfg.SetupCommand, cfg.MaxRun = command, maxRun
	h, err := New(clusterName, cfg, nil, nil, WithCheckout("work", "main", origin))
	require.NoError(t, err)

	run := exec.CommandContext(t.Context(), "bash", "-c", h.setupScript()) //nolint:gosec // the script under test
	run.Env = append(run.Environ(), own...)
	out, err := run.CombinedOutput()
	require.NotNil(t, run.ProcessState, "%v: %s", err, out)

	return filepath.Join(home, "beehest-setup", "work"), run.ProcessState.ExitCode()
}

func TestSetupLimit_ACommandWithQuotesPipesAndExportsWorksAndKeepsItsExitCode(t *testing.T) {
	t.Parallel()

	folder, code := runSetup(t, `export WORD="a b" && echo "$WORD" 'it'\''s' | tr a-z A-Z > out && false || echo recovered >> out
cat <<EOF >> out
$WORD
EOF
exit 7`, time.Minute)

	assert.Equal(t, 7, code)

	out, err := os.ReadFile(filepath.Join(folder, "out")) //nolint:gosec // a path the test made
	require.NoError(t, err)
	assert.Equal(t, "A B IT'S\nrecovered\na b\n", string(out))
}

func TestSetupLimit_AFailedLineStopsTheSetupWithItsExitCode(t *testing.T) {
	t.Parallel()

	folder, code := runSetup(t, "(exit 3)\ntouch after", time.Minute)

	assert.Equal(t, 3, code)
	assert.NoFileExists(t, filepath.Join(folder, "after"))
}

func TestSetupLimit_ACommandThatHangsEndsAsFailedAtTheRunLimit(t *testing.T) {
	t.Parallel()

	began := time.Now()
	folder, code := runSetup(t, "sleep 60 | cat\ntouch after", time.Second)

	assert.Equal(t, 124, code)
	assert.Less(t, time.Since(began), 30*time.Second)
	assert.NoFileExists(t, filepath.Join(folder, "after"))
}

// setupBody returns the script inside the time limit of the task file text.
func setupBody(t *testing.T, text string) string {
	t.Helper()

	script, err := strconv.Unquote(strings.TrimSuffix(strings.TrimPrefix(text, "setup: "), "\n"))
	require.NoError(t, err)

	quoted, ok := strings.CutPrefix(script, "timeout -k 30 43200 bash -c '")
	require.True(t, ok, script)

	return strings.ReplaceAll(strings.TrimSuffix(quoted, "'"), `'\''`, "'")
}
