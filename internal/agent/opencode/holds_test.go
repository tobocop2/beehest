package opencode_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/exectest"
)

const (
	form1 = "export ses_1"
	form2 = "session export ses_1 --standalone"
)

// fakeProgram writes a fake opencode in a new folder and returns the folder and the file where the fake logs each call after the version.
// The fake prints version, runs tail for the argument list form and exits with 1 for every other one. A line of the log holds the data home, the folder,
// the OPENCODE_DB variable and the arguments.
func fakeProgram(t *testing.T, version, form, tail string) (bin, calls string) {
	t.Helper()

	bin = t.TempDir()
	calls = filepath.Join(bin, "calls")
	script := "#!/bin/sh\n" + answersVersion(version) +
		"echo \"$XDG_DATA_HOME|$(pwd -P)|$OPENCODE_DB|$*\" >> '" + calls + "'\n" +
		fmt.Sprintf("if [ \"$*\" = \"%s\" ]; then %s; fi\nexit 1\n", form, tail)
	require.NoError(t, exectest.Write(filepath.Join(bin, "opencode"), script))

	return bin, calls
}

// engineEnv is the environment of an engine whose PATH holds bin.
func engineEnv(bin string) map[string]string {
	return map[string]string{"PATH": bin + ":/bin:/usr/bin"}
}

// holdsRun is what a fake opencode saw when the adapter asked it whether it holds a session.
type holdsRun struct {
	held        bool
	calls       string
	login, work string
}

// holdsWith asks whether the fake opencode holds the session ses_1. The fake exits with code for the argument list form.
func holdsWith(t *testing.T, version, form string, code int) holdsRun {
	t.Helper()

	bin, calls := fakeProgram(t, version, form, fmt.Sprintf("exit %d", code))
	login, work := t.TempDir(), t.TempDir()

	held := opencode.HoldsBy("opencode")(context.Background(), agent.PlainAsker, engineEnv(bin), login, work, "ses_1")
	text, err := os.ReadFile(filepath.Clean(calls))
	require.NoError(t, err)

	return holdsRun{held: held, calls: string(text), login: login, work: work}
}

func TestHolds_Version1AsksTheExportCommandAndReadsExitCodeZeroAsYes(t *testing.T) {
	t.Parallel()

	run := holdsWith(t, "1.19.5", form1, 0)

	assert.True(t, run.held)
	assert.Contains(t, run.calls, "|"+form1+"\n")
}

func TestHolds_Version1ReadsExitCodeOneAsNo(t *testing.T) {
	t.Parallel()

	assert.False(t, holdsWith(t, "1.19.5", form1, 1).held)
}

func TestHolds_Version2AsksTheSessionExportCommandWithStandaloneAndReadsExitCodeZeroAsYes(t *testing.T) {
	t.Parallel()

	run := holdsWith(t, "2.2.5", form2, 0)

	assert.True(t, run.held)
	assert.Contains(t, run.calls, "|"+form2+"\n")
}

func TestHolds_Version2ReadsExitCodeOneAsNo(t *testing.T) {
	t.Parallel()

	assert.False(t, holdsWith(t, "2.2.5", form2, 1).held)
}

func TestHolds_Version2DoesNotAskTheVersion1Form(t *testing.T) {
	t.Parallel()

	run := holdsWith(t, "2.2.5", form1, 0)

	assert.False(t, run.held)
	assert.NotContains(t, run.calls, "|"+form1+"\n")
}

func TestHolds_Version1DoesNotAskTheVersion2Form(t *testing.T) {
	t.Parallel()

	run := holdsWith(t, "1.19.5", form2, 0)

	assert.False(t, run.held)
	assert.NotContains(t, run.calls, "|"+form2+"\n")
}

func TestHolds_TheQueryRunsInTheWorkFolderWithTheLoginFolderAsTheDataHome(t *testing.T) {
	t.Parallel()

	run := holdsWith(t, "1.19.5", form1, 0)

	work, err := filepath.EvalSymlinks(run.work)
	require.NoError(t, err)
	assert.Contains(t, run.calls, run.login+"|"+work+"||"+form1+"\n")
}

func TestHolds_TheQueryGetsTheEnvironmentOfARunAndNoOtherVariableOfTheEngine(t *testing.T) {
	t.Parallel()

	bin, calls := fakeProgram(t, "1.19.5", form1, "exit 0")
	env := engineEnv(bin)
	env["OPENCODE_DB"] = "/elsewhere/other.db"
	login, work := t.TempDir(), t.TempDir()

	held := opencode.HoldsBy("opencode")(context.Background(), agent.PlainAsker, env, login, work, "ses_1")
	text, err := os.ReadFile(filepath.Clean(calls))
	require.NoError(t, err)

	realWork, err := filepath.EvalSymlinks(work)
	require.NoError(t, err)
	assert.True(t, held)
	assert.Equal(t, login+"|"+realWork+"||"+form1+"\n", string(text), "the data home is the login folder, and OPENCODE_DB of the engine does not reach the query")
}

func TestHolds_AVersionCallThatExitsWithAnErrorIsNoWhateverItPrints(t *testing.T) {
	t.Parallel()

	bin := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "opencode"), "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 2.2.5; exit 1; fi\nexit 0\n"))

	assert.False(t, opencode.HoldsBy("opencode")(context.Background(), agent.PlainAsker, engineEnv(bin), t.TempDir(), t.TempDir(), "ses_1"))
}

func TestHolds_AnUnreadableVersionIsNo(t *testing.T) {
	t.Parallel()

	bin := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "opencode"), "#!/bin/sh\necho dev\nexit 0\n"))

	assert.False(t, opencode.HoldsBy("opencode")(context.Background(), agent.PlainAsker, engineEnv(bin), t.TempDir(), t.TempDir(), "ses_1"))
}

func TestHolds_AMissingProgramIsNo(t *testing.T) {
	t.Parallel()

	assert.False(t, opencode.HoldsBy("opencode")(context.Background(), agent.PlainAsker, engineEnv(t.TempDir()), t.TempDir(), t.TempDir(), "ses_1"))
}

// The hook of the profile is the one that the engine calls, so the test goes through it: no caller can pass a limit, and a hung export stops at the limit of 10 seconds.
func TestProfile_AnExportThatHangsIsNoAfterTheLimitOfTenSeconds(t *testing.T) {
	t.Parallel()

	bin, _ := fakeProgram(t, "1.19.5", form1, "sleep 60; exit 0")
	start := time.Now()

	held := opencode.Adapter{}.Profile().Holds(context.Background(), agent.PlainAsker, engineEnv(bin), t.TempDir(), t.TempDir(), "ses_1")

	assert.False(t, held)
	assert.GreaterOrEqual(t, time.Since(start), 10*time.Second, "the call runs to its limit and not to the end of the export")
	assert.Less(t, time.Since(start), 30*time.Second, "the call stops at its limit and does not wait for the export")
}

func TestHolds_AnEndedContextIsNoAndStartsNoProgram(t *testing.T) {
	t.Parallel()

	bin, calls := fakeProgram(t, "1.19.5", form1, "exit 0")
	ctx, stop := context.WithCancel(context.Background())
	stop()

	assert.False(t, opencode.HoldsBy("opencode")(ctx, agent.PlainAsker, engineEnv(bin), t.TempDir(), t.TempDir(), "ses_1"))
	assert.NoFileExists(t, calls)
}

func TestProfile_AsksTheOpenCodeOnThePathWhetherItHoldsTheSessionOfALostRun(t *testing.T) {
	t.Parallel()

	bin, calls := fakeProgram(t, "2.2.5", form2, "exit 0")

	hold := opencode.New().Profile().Holds
	require.NotNil(t, hold)
	assert.True(t, hold(context.Background(), agent.PlainAsker, engineEnv(bin), t.TempDir(), t.TempDir(), "ses_1"))

	text, err := os.ReadFile(filepath.Clean(calls))
	require.NoError(t, err)
	assert.Contains(t, string(text), "|"+form2+"\n")
}

func TestTranscriptPath_KeepsADistinctPlaceholderPathForEachSession(t *testing.T) {
	t.Parallel()

	adapter := opencode.New()

	assert.NotEqual(t, adapter.TranscriptPath("/login", "/work", "a"), adapter.TranscriptPath("/login", "/work", "b"))
}
