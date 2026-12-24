package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
	"golang.org/x/mod/modfile"

	"github.com/tobocop2/beehest/internal/exectest"
)

// Go refuses to install a program from a module whose go.mod has a replace line or an exclude line.
func TestGoInstall_TheModuleHasNoReplaceAndNoExcludeLine(t *testing.T) {
	t.Parallel()

	text, err := os.ReadFile(flowRepoPath(t, "go.mod"))
	require.NoError(t, err)

	mod, err := modfile.Parse("go.mod", text, nil)
	require.NoError(t, err)

	assert.Empty(t, mod.Replace, "go install refuses a module with a replace line")
	assert.Empty(t, mod.Exclude, "go install refuses a module with an exclude line")
}

// fakeGoInstall logs its call and its folders, fails as many times as $FAILS says, and then installs a beehest that prints $PRINTS.
const fakeGoInstall = `#!/bin/sh
echo "go $* cwd=$PWD gobin=$GOBIN gomodcache=$GOMODCACHE gowork=$GOWORK" >> "$CALLS"
if [ "$(wc -l < "$CALLS")" -le "$FAILS" ]; then
	echo "no route to the proxy" >&2
	exit 1
fi
mkdir -p "$GOBIN"
printf '#!/bin/sh\necho "%s"\n' "$PRINTS" > "$GOBIN/beehest"
chmod +x "$GOBIN/beehest"
`

func TestGoInstall_TheReleaseCheckInstallsTheTagInAFreshFolderAndReadsTheVersion(t *testing.T) {
	t.Parallel()

	for name, row := range map[string]struct {
		tag, prints string
		fails       string
		calls       int
		waited      int
		refusal     string
	}{
		"the program prints the tag":         {tag: "v1.2.3", prints: "beehest 1.2.3", fails: "0", calls: 1},
		"a lookup that fails is tried again": {tag: "v1.2.3-alpha.4", prints: "beehest 1.2.3-alpha.4", fails: "2", calls: 3, waited: 30},
		"another version":                    {tag: "v1.2.3", prints: "beehest 1.2.2", fails: "0", calls: 1, refusal: `prints "beehest 1.2.2", not "beehest 1.2.3"`},
		// The module proxy can say for 30 minutes that a new tag does not exist.
		"an install that never succeeds": {tag: "v1.2.3", prints: "beehest 1.2.3", fails: "999", calls: 121, waited: 30 * 60, refusal: "go install still fails after 30 minutes of waits"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			bin, calls := t.TempDir(), filepath.Join(t.TempDir(), "calls")
			require.NoError(t, exectest.Write(filepath.Join(bin, "go"), fakeGoInstall))
			require.NoError(t, exectest.Write(filepath.Join(bin, "sleep"), "#!/bin/sh\necho \"$1\" >> \"$CALLS.sleeps\"\n"))

			command := exec.CommandContext(t.Context(), "sh", flowRepoPath(t, "scripts", "check-go-install.sh"), row.tag) //nolint:gosec // G204: the arguments are constants of this test
			command.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "CALLS=" + calls, "PRINTS=" + row.prints, "FAILS=" + row.fails, "TMPDIR=" + t.TempDir()}

			out, err := command.CombinedOutput()
			if row.refusal == "" {
				require.NoError(t, err, string(out))
			} else {
				require.Error(t, err, string(out))
				assert.Contains(t, string(out), row.refusal)
			}

			log, err := os.ReadFile(filepath.Clean(calls))
			require.NoError(t, err)

			lines := strings.Split(strings.TrimSpace(string(log)), "\n")
			require.Len(t, lines, row.calls, string(log))
			assert.Contains(t, lines[0], "go install github.com/tobocop2/beehest/cmd/beehest@"+row.tag+" ")
			// The program and the module cache are in the folder that the call runs in, and that folder is not this checkout.
			assert.Equal(t, row.waited, slept(t, calls+".sleeps"))
			folders := regexp.MustCompile(`cwd=(\S+) gobin=(\S+)/bin gomodcache=(\S+)/mod gowork=off$`).FindStringSubmatch(lines[0])
			require.NotNil(t, folders, lines[0])
			assert.Equal(t, []string{folders[1], folders[1]}, folders[2:])
			assert.NotContains(t, folders[1], filepath.Dir(flowRepoPath(t, "go.mod")))
		})
	}
}

// slept returns the sum of the seconds that the fake sleep wrote to the file.
func slept(t *testing.T, file string) int {
	t.Helper()

	text, err := os.ReadFile(filepath.Clean(file))
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}

	require.NoError(t, err)

	sum := 0

	for line := range strings.FieldsSeq(string(text)) {
		seconds, err := strconv.Atoi(line)
		require.NoError(t, err)

		sum += seconds
	}

	return sum
}

// The release workflow runs the check of go install on Linux and on macOS, after the release.
func TestGoInstall_TheReleaseWorkflowRunsTheCheckOnLinuxAndMacOS(t *testing.T) {
	t.Parallel()

	text, err := os.ReadFile(flowRepoPath(t, ".github", "workflows", "release.yaml"))
	require.NoError(t, err)

	var workflow struct {
		Jobs map[string]map[string]any `yaml:"jobs"`
	}

	require.NoError(t, yaml.Unmarshal(text, &workflow))

	job := workflow.Jobs["go-install"]
	// A republish of an older tag checks out a tree that can lack the check and that go install can refuse, so it starts no job.
	assert.Equal(t, "github.event_name == 'push'", job["if"])
	assert.NotContains(t, job, "continue-on-error")
	// The job outlives the 30 minutes that the script waits for the module proxy.
	assert.Greater(t, job["timeout-minutes"], 30)

	list, ok := job["steps"].([]any)
	require.True(t, ok)

	at := slices.IndexFunc(list, func(step any) bool {
		fields, ok := step.(map[string]any)

		return ok && fields["name"] == "Install the tag with go install"
	})
	require.GreaterOrEqual(t, at, 0)

	step, ok := list[at].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, `sh scripts/check-go-install.sh "$TAG"`, step["run"])
	assert.NotContains(t, step, "if")
	assert.NotContains(t, step, "continue-on-error")
	assert.Contains(t, string(text), "os: [ubuntu-latest, macos-latest]")
}
