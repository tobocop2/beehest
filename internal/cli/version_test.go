package cli_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
)

// versionOutput runs the command line over a build of the version given and returns the exit code and the standard output.
func versionOutput(t *testing.T, version string, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), args, cli.BuildInfo{Version: version}, map[string]string{}, &stdout, &stderr)

	return code, stdout.String(), stderr.String()
}

func TestVersionCommand_PrintsTheLineOfTheVersionFlag(t *testing.T) {
	t.Parallel()

	for _, version := range []string{"dev", "1.2.3", "dev-0123456789ab-dirty", "0.0.0-20261206120000-abcdef123456-dirty", "1.2.3-rc.1", "x"} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()

			flagCode, flagOut, _ := versionOutput(t, version, "--version")
			code, out, stderr := versionOutput(t, version, "version")

			require.Equal(t, 0, flagCode)
			assert.Equal(t, 0, code)
			assert.Empty(t, stderr)
			assert.Equal(t, "beehest "+version+"\n", out)
			assert.Equal(t, flagOut, out, "the command and the flag print the same bytes")
		})
	}
}

func TestVersionCommand_RefusesAnArgument(t *testing.T) {
	t.Parallel()

	code, out, stderr := versionOutput(t, "1.2.3", "version", "extra")

	assert.Equal(t, 1, code)
	assert.Empty(t, out)
	assert.Contains(t, stderr, "beehest: ")
	assert.Contains(t, stderr, "extra")
}

func TestVersionCommand_IsListedInTheRootHelp(t *testing.T) {
	t.Parallel()

	code, out, _ := versionOutput(t, "1.2.3", "--help")
	require.Equal(t, 0, code)

	var listed string

	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "version ") {
			listed = strings.TrimSpace(line)
		}
	}

	assert.Contains(t, listed, "Print the version of this build")
}
