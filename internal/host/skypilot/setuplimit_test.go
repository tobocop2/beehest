package skypilot

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runSetup runs the set-up script of a launch over a real clone, and returns the folder of the clone and the exit code.
// With a bashrc it runs the script as SkyPilot does: in a script file that `bash -i` runs, after `source ~/.bashrc`. With none it runs the script in a bash with no start file.
func runSetup(t *testing.T, bashrc, command string, maxRun time.Duration) (string, int) {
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

	words := []string{"-c", h.setupScript()}

	if bashrc != "" {
		script := filepath.Join(home, "sky_app")
		require.NoError(t, os.WriteFile(filepath.Join(home, ".bashrc"), []byte(bashrc), 0o600))
		require.NoError(t, os.WriteFile(script, []byte("source ~/.bashrc\n"+h.setupScript()+"\n"), 0o600))

		words = []string{"-i", script}
	}

	run := exec.CommandContext(t.Context(), "bash", words...) //nolint:gosec // the script under test
	run.Env = append(run.Environ(), own...)
	// An interactive bash takes the terminal of its session, so it gets a session of its own.
	run.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, err := run.CombinedOutput()
	require.NotNil(t, run.ProcessState, "%v: %s", err, out)

	return filepath.Join(home, "beehest-setup", "work"), run.ProcessState.ExitCode()
}

func TestSetupLimit_ACommandWithQuotesPipesAndExportsWorksAndKeepsItsExitCode(t *testing.T) {
	t.Parallel()

	folder, code := runSetup(t, "", `export WORD="a b" && echo "$WORD" 'it'\''s' | tr a-z A-Z > out && false || echo recovered >> out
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

	folder, code := runSetup(t, "", "(exit 3)\ntouch after", time.Minute)

	assert.Equal(t, 3, code)
	assert.NoFileExists(t, filepath.Join(folder, "after"))
}

func TestSetupLimit_ACommandThatHangsEndsAsFailedAtTheRunLimit(t *testing.T) {
	t.Parallel()

	began := time.Now()
	folder, code := runSetup(t, "", "sleep 60 | cat\ntouch after", time.Second)

	assert.Equal(t, 124, code)
	assert.Less(t, time.Since(began), 30*time.Second)
	assert.NoFileExists(t, filepath.Join(folder, "after"))
}

// userShell is a ~/.bashrc with each kind of state that a set-up command can use.
const userShell = `shopt -s extglob nullglob
set -o pipefail
set -e
kept='a value'
plain() { echo "plain $1"; }
my-tool() { echo hyphen; }
pattern() { case $1 in +(a)) echo extglob ;; esac; }
alias hello='echo alias'
`

func TestSetupLimit_TheSetupCommandSeesTheShellThatRunsTheSetup(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ command, want string }{
		"a function that is not exported": {"plain x > out\nmy-tool >> out\npattern aa >> out", "plain x\nhyphen\nextglob\n"},
		"an alias":                        {"hello > out", "alias\n"},
		"a variable that is not exported": {`echo "$kept" > out`, "a value\n"},
		"a shell option":                  {"shopt -q nullglob && echo nullglob > out", "nullglob\n"},
		"a set option":                    {"[[ -o pipefail ]] && echo pipefail > out", "pipefail\n"},
	} {
		folder, code := runSetup(t, userShell, tc.command, time.Minute)

		assert.Equal(t, 0, code, name)

		out, err := os.ReadFile(filepath.Join(folder, "out")) //nolint:gosec // a path the test made
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, string(out), name)
	}
}

func TestSetupLimit_AShellThatExportsItsOptionsStillRunsTheSetup(t *testing.T) {
	t.Parallel()

	folder, code := runSetup(t, userShell+"export SHELLOPTS\n", "plain x > out", time.Minute)

	assert.Equal(t, 0, code)

	out, err := os.ReadFile(filepath.Join(folder, "out")) //nolint:gosec // a path the test made
	require.NoError(t, err)
	assert.Equal(t, "plain x\n", string(out))
}

func TestSetupLimit_ASetupCommandThatReadsBashrcAgainUsesWhatItAdded(t *testing.T) {
	t.Parallel()

	// The start of the stock ~/.bashrc of Ubuntu and Debian: a shell that is not interactive reads nothing more.
	const stock = "case $- in *i*) ;; *) return ;; esac\n"

	folder, code := runSetup(t, stock, `mkdir "$HOME/tool"
printf '#!/bin/sh\necho tool\n' > "$HOME/tool/installed-tool"
chmod +x "$HOME/tool/installed-tool"
echo 'export PATH="$HOME/tool:$PATH"' >> "$HOME/.bashrc"
source "$HOME/.bashrc"
installed-tool > out`, time.Minute)

	assert.Equal(t, 0, code)

	out, err := os.ReadFile(filepath.Join(folder, "out")) //nolint:gosec // a path the test made
	require.NoError(t, err)
	assert.Equal(t, "tool\n", string(out))
}

func TestSetupLimit_TheTextOfTheCommandIsInNoProcessList(t *testing.T) {
	t.Parallel()

	folder, code := runSetup(t, userShell, ": literal-of-the-command\nps -eww -o args > out", time.Minute)

	assert.Equal(t, 0, code)

	out, err := os.ReadFile(filepath.Join(folder, "out")) //nolint:gosec // a path the test made
	require.NoError(t, err)
	assert.Contains(t, string(out), "bash -i /dev/fd/3")
	assert.NotContains(t, string(out), "literal-of-the-command")
}

func TestSetupLimit_ALineOfTheCommandThatIsTheEndMarkDoesNotEndTheScript(t *testing.T) {
	t.Parallel()

	folder, code := runSetup(t, "", "cat > out <<'END'\nBEEHEST_SETUP\nBEEHEST_SETUP_\nEND\nexit 7", time.Minute)

	assert.Equal(t, 7, code)

	out, err := os.ReadFile(filepath.Join(folder, "out")) //nolint:gosec // a path the test made
	require.NoError(t, err)
	assert.Equal(t, "BEEHEST_SETUP\nBEEHEST_SETUP_\n", string(out))
}

func TestSetupLimit_AFunctionThatTheShellOfSkyPilotExportsIsThere(t *testing.T) {
	t.Parallel()

	// SkyPilot loads conda under `set -a`, so its functions are exported.
	folder, code := runSetup(t, "set -a\nactivate() { echo \"active $1\"; }\nset +a\n", "activate base > out", time.Minute)

	assert.Equal(t, 0, code)

	out, err := os.ReadFile(filepath.Join(folder, "out")) //nolint:gosec // a path the test made
	require.NoError(t, err)
	assert.Equal(t, "active base\n", string(out))
}

func TestSetupLimit_AHangEndsWithItsChildrenWhenTheShellHasJobControl(t *testing.T) {
	t.Parallel()

	began := time.Now()
	folder, code := runSetup(t, "set -m\n", "sleep 60 &\necho $! > child\nwait", time.Second)

	assert.Equal(t, 124, code)
	assert.Less(t, time.Since(began), 30*time.Second)

	text, err := os.ReadFile(filepath.Join(folder, "child")) //nolint:gosec // a path the test made
	require.NoError(t, err)

	child, err := strconv.Atoi(strings.TrimSpace(string(text)))
	require.NoError(t, err)
	assert.Eventually(t, func() bool { return syscall.Kill(child, 0) != nil }, 10*time.Second, 50*time.Millisecond, "the child is gone")
}

// setupBody returns the script that the new bash of the set-up reads, from the text of a task file.
func setupBody(t *testing.T, text string) string {
	t.Helper()

	script, err := strconv.Unquote(strings.TrimSuffix(strings.TrimPrefix(text, "setup: "), "\n"))
	require.NoError(t, err, text)

	body, ok := strings.CutPrefix(script, "timeout -k 30 43200 bash -i /dev/fd/3 3<<'BEEHEST_SETUP'\n")
	require.True(t, ok, script)

	body, ok = strings.CutSuffix(body, "\nBEEHEST_SETUP")
	require.True(t, ok, script)

	return body
}
