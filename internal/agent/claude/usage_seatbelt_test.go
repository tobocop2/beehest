package claude_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/sandbox/seatbelt"
)

// TestUsageReader_UnderSeatbeltTheCLIOpensItsTemporaryFolderAndWritesNowhereElse runs a real sh under the real Seatbelt profile. The sh opens
// <CLAUDE_CODE_TMPDIR>/claude-<uid>, or /tmp/claude-<uid> with no variable, as the CLI does, and tries three writes outside the plan: a folder of the test,
// a file directly under /tmp, and a file in the temporary root beside its own folder.
func TestUsageReader_UnderSeatbeltTheCLIOpensItsTemporaryFolderAndWritesNowhereElse(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "darwin" {
		t.Skip("Seatbelt runs on macOS only")
	}

	enforcer := seatbelt.New()
	require.NoError(t, enforcer.Check())

	outside := t.TempDir()
	root := t.TempDir()
	beside := filepath.Join(agent.UsageTempRoot(root), "beside")
	inTmp := filepath.Join("/tmp", "beehest-usage-probe-"+strconv.Itoa(os.Getpid())+"-"+filepath.Base(outside))

	t.Cleanup(func() { _ = os.Remove(inTmp) })

	home := "${CLAUDE_CODE_TMPDIR:-/tmp}/claude-" + strconv.Itoa(os.Getuid())
	runner := login(t)
	cli := fake(t, "echo wrote > '"+filepath.Join(outside, "wrote")+"' 2>/dev/null\n"+
		"echo wrote > '"+inTmp+"' 2>/dev/null\n"+
		"echo wrote > \"$(dirname \"$CLAUDE_CODE_TMPDIR\")/beside\" 2>/dev/null\n"+
		"mkdir -p \""+home+"\" && echo open > \""+home+"/lock\" || { echo \"EPERM: operation not permitted, open '"+home+"'\" >&2; exit 1; }\n"+answer)

	// The positive control: under a layer that confines nothing, the CLI writes each place that the plan does not name.
	usageOf(t, claude.UsageReader{Base: cli.base, Outer: passThrough{}, Temp: root}.Read(t.Context(), runner))
	require.FileExists(t, filepath.Join(outside, "wrote"))
	require.FileExists(t, inTmp)
	require.FileExists(t, beside)
	require.NoError(t, os.Remove(filepath.Join(outside, "wrote")))
	require.NoError(t, os.Remove(inTmp))
	require.NoError(t, os.Remove(beside))

	usage := usageOf(t, claude.UsageReader{Base: cli.base, Outer: enforcer, Temp: root}.Read(t.Context(), runner))

	assert.InDelta(t, 12.5, fiveHourOf(usage).Percent, 0, "the CLI ran under Seatbelt, opened its temporary folder and answered")
	assert.NoFileExists(t, filepath.Join(outside, "wrote"), "the CLI cannot write outside its folders")
	assert.NoFileExists(t, inTmp, "the CLI cannot write a file directly under /tmp")
	assert.NoFileExists(t, beside, "the CLI cannot write the temporary root beside its own folder")
}
