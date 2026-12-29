package opencode_test

import (
	"bytes"
	"context"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/agenttest"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
)

func TestAdapter_PassesTheConformanceSuite(t *testing.T) {
	t.Parallel()

	costLine := fixtureLines(t, "ok.jsonl")[2]

	agenttest.TestAdapter(t, func() agent.Adapter { return opencode.New() }, agenttest.WithCostLine(costLine),
		agenttest.WithServer(agenttest.ServerSample{
			ListenLine: "server listening on http://127.0.0.1:46149", ListenURL: "http://127.0.0.1:46149",
			TakenLine: "  [cause]: Error: Failed to start server. Is port 46149 in use?",
			Models:    modelsAnswer(builtInEntry, stubEntry), Model: "stubprov/m", BaseURL: "http://127.0.0.1:18080/v1",
			Config:      configAnswer(document(`{"model":{"providerID":"stubprov","model":"m"}}`)), Named: "stubprov/m",
			IdleAnswers: []string{`{"data":[]}` + "\n", `{"data":{}}` + "\n"},
			BusyAnswers: []string{`{"data":[{"kind":"shell","id":"sh_1","status":"running"}]}`, `{"data":{"ses_1":{"type":"running"}}}`},
			BusyIDs:     []string{"ses_1", "sh_1"},
		}))
}

func TestProfile_RunsJSONOutputWithNoPermissionAutoApprove(t *testing.T) {
	t.Parallel()

	p := opencode.New().Profile()

	assert.Equal(t, "opencode", p.Binary)
	assert.Equal(t, []string{"run", "--format", "json"}, p.Args)
	assert.NotContains(t, p.Args, "--auto", "an auto run would approve paths outside the work folder")
	assert.Equal(t, "--model", p.ModelFlag)
	assert.Equal(t, []string{"XDG_DATA_HOME"}, p.ConfigVars)
	assert.Empty(t, p.TokenVar)
}

func TestProfile_TheSeedOfAConfinedRunCarriesTheLoginAndTheConfigOfTheOperator(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"opencode/auth.json", "opencode/opencode.json"}, opencode.New().Profile().Seed)
}

func TestProfile_HasNoNativeCapsAndStreamsItsCost(t *testing.T) {
	t.Parallel()

	p := opencode.New().Profile()

	assert.Empty(t, p.TurnsFlag)
	assert.Empty(t, p.BudgetFlag)
	assert.True(t, p.StreamsCost)
}

func TestProfile_DeclaresNoUsageWindowBecauseTheUsageIsUnknown(t *testing.T) {
	t.Parallel()

	assert.Empty(t, opencode.New().Profile().Windows)

	_, known := opencode.New().ReadUsage(t.Context(), model.Runner{Name: "o", Agent: opencode.Name}).Usage()
	assert.False(t, known)
}

func TestAgent_ASandboxedRunWithNoEnforcerEndsItsStepNotStarted(t *testing.T) {
	t.Parallel()

	profile := opencode.New().Profile()
	assert.True(t, profile.Sandbox)
	assert.True(t, profile.Confine, "OpenCode has no sandbox of its own, so the runner confines the whole CLI")

	dir := t.TempDir()

	result := agent.Runner{}.Run(context.Background(), agent.Spec{
		Adapter: opencode.New(), Runner: model.Runner{Name: "r", Agent: opencode.Name, ConfigDir: dir}, ConfigFolder: dir,
		Dir: dir, Prompt: "p", Env: map[string]string{"PATH": dir}, Sandbox: &agent.SandboxPlan{Work: dir},
	})

	assert.Equal(t, agent.OutcomeNotStarted, result.Outcome)
	assert.Contains(t, result.Note, "step names no enforcer")
	assert.Contains(t, result.Note, `sandbox = "off"`)
	assert.NotContains(t, result.Note, "sandbox = None")
}

func TestProfile_HasNoEditArguments(t *testing.T) {
	t.Parallel()

	p := opencode.New().Profile()

	assert.Empty(t, p.NoEditArgs)
	assert.Empty(t, p.EditArgs)
}

func TestProfile_ResumeNamesTheSessionAndNeverContinuesTheLastOne(t *testing.T) {
	t.Parallel()

	p := opencode.New().Profile()

	assert.Equal(t, []string{"--session", "ses_1"}, p.Resume("ses_1"))
	assert.False(t, p.ResumeLast)
}

func TestReadUsage_IsUnknownWithTheReasonThatTheAgentReportsNone(t *testing.T) {
	t.Parallel()

	reading := opencode.New().ReadUsage(t.Context(), model.Runner{Name: "r", Agent: opencode.Name})

	_, known := reading.Usage()

	assert.False(t, known)
	assert.Equal(t, "the opencode agent cannot report usage", reading.Reason())
}

func TestTranscriptPath_NamesOneFileForEachSessionThatNoFileHolds(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	adapter := opencode.New()

	assert.Equal(t, filepath.Join(dir, "opencode", "session", "ses_1"), adapter.TranscriptPath(dir, "/work", "ses_1"))
	assert.NotEqual(t, adapter.TranscriptPath(dir, "/work", "ses_1"), adapter.TranscriptPath(dir, "/work", "ses_2"))
	assert.NoFileExists(t, adapter.TranscriptPath(dir, "/work", "ses_1"))
}

// answersVersion is the script lines of a fake opencode that prints version for --version and exits.
func answersVersion(version string) string {
	return "if [ \"$1\" = \"--version\" ]; then echo " + version + "; exit 0; fi\n" + servesWithTheTestBinary()
}

// fakeEcho prints the arguments and then replays a fixture.
func fakeEcho(fixture string) string {
	return "#!/bin/sh\n" + answersVersion("1.19.5") + "echo \"args=$*\" >&2\ncat > /dev/null\ncat '" + fixture + "'\n"
}

func run(t *testing.T, change func(*agent.Spec)) (agent.Result, string) {
	t.Helper()

	dir := t.TempDir()
	fixture, err := filepath.Abs("testdata/ok.jsonl")
	require.NoError(t, err)
	require.NoError(t, exectest.Write(filepath.Join(dir, "opencode"), fakeEcho(fixture)))

	var out bytes.Buffer

	spec := agent.Spec{
		Adapter: opencode.New(), Runner: model.Runner{Name: "r", Agent: opencode.Name, ConfigDir: dir}, ConfigFolder: dir,
		Dir: dir, Prompt: "go", Env: map[string]string{"PATH": dir + ":/bin:/usr/bin"}, Log: &out,
	}
	change(&spec)

	return agent.Runner{}.Run(context.Background(), spec), out.String()
}

func TestRun_AResumeNamesTheSessionInTheArguments(t *testing.T) {
	t.Parallel()

	result, _ := run(t, func(s *agent.Spec) { s.Resume = "ses_1"; s.Model = "p/m" })

	assert.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)
	assert.Contains(t, result.Stderr, "args=run --format json --model p/m --session ses_1")
}

func TestRun_AResumeOn2_2_5RunsWithAPrivateServerAndNamesTheSession(t *testing.T) {
	t.Parallel()

	script := "#!/bin/sh\n" + answersVersion("2.2.5") + "echo \"args=$*\" >&2\ncat > /dev/null\ncat '" + absolute(t, "testdata/ok-2x.jsonl") + "'\n"
	result := scriptedRun(t, script, func(s *agent.Spec) { s.Resume = "ses_1"; s.Model = "p/m" })

	assert.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)
	assert.Regexp(t, `args=run --format json --server http://127\.0\.0\.1:\d+ --model p/m --session ses_1\n`, result.Stderr)
}

func TestLaunch_ATwoXStepStartsServeOnAPickedPortAndRunsWithServer(t *testing.T) {
	t.Parallel()

	script := "#!/bin/sh\n" + answersVersion("2.5.1") + "echo \"args=$*\" >&2\n" +
		"url=$(echo \"$*\" | sed -n 's/.*--server \\([^ ]*\\).*/\\1/p')\n" +
		"curl -fsS -u \"opencode:$OPENCODE_PASSWORD\" \"$url\" > /dev/null && echo reached >&2\ncat > /dev/null\ncat '" + absolute(t, "testdata/ok-2x.jsonl") + "'\n"
	result := scriptedRun(t, script, func(*agent.Spec) {})

	assert.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)
	assert.Regexp(t, `args=run --format json --server http://127\.0\.0\.1:\d+\n`, result.Stderr)
	assert.Contains(t, result.Stderr, "reached\n", "the server that the runner started listens on the port that the step names")
}

func TestLaunch_TheStepReachesItsServerWithThePasswordOfTheRunAndNotWithout(t *testing.T) {
	t.Parallel()

	script := "#!/bin/sh\n" + answersVersion("2.5.1") +
		"url=$(echo \"$*\" | sed -n 's/.*--server \\([^ ]*\\).*/\\1/p')\n" +
		"echo \"password=$OPENCODE_PASSWORD.\" >&2\n" +
		"curl -fsS -u \"opencode:$OPENCODE_PASSWORD\" \"$url\" > /dev/null && echo with-password-reached >&2\n" +
		"curl -fsS \"$url\" > /dev/null || echo without-password-refused >&2\n" +
		"cat > /dev/null\ncat '" + absolute(t, "testdata/ok-2x.jsonl") + "'\n"
	first := scriptedRun(t, script, func(*agent.Spec) {})
	second := scriptedRun(t, script, func(*agent.Spec) {})

	assert.Equal(t, agent.OutcomeExited, first.Outcome, first.Note)
	assert.Contains(t, first.Stderr, "with-password-reached\n", "the server and the step get the same password")
	assert.Contains(t, first.Stderr, "without-password-refused\n", "a client with no password gets no answer")
	assert.Contains(t, second.Stderr, "with-password-reached\n")

	password := regexp.MustCompile(`password=([^.\n]*)\.\n`)
	one, two := password.FindStringSubmatch(first.Stderr), password.FindStringSubmatch(second.Stderr)
	require.Len(t, one, 2, first.Stderr)
	require.Len(t, two, 2, second.Stderr)
	assert.NotEmpty(t, one[1], "the step has a password")
	assert.NotEqual(t, one[1], two[1], "each run gets a password of its own")
}

func TestLaunch_AServerThatFailsToStartFailsTheStepWithItsErrorLine(t *testing.T) {
	t.Parallel()

	script := "#!/bin/sh\n" + "if [ \"$1\" = \"--version\" ]; then echo 2.5.1; exit 0; fi\n" +
		"if [ \"$1\" = serve ]; then echo '{\"type\":\"error\",\"error\":{\"type\":\"unknown\",\"message\":\"Failed to start server on port '\"$3\"'\"}}'; exit 1; fi\n" +
		"echo ran-the-step >&2\n"

	var out bytes.Buffer

	result := scriptedRun(t, script, func(s *agent.Spec) { s.Log = &out })

	assert.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)
	assert.Equal(t, 1, result.ExitCode, "the run ends with the exit code of the server")
	assert.Contains(t, out.String(), `"message":"Failed to start server on port `, "the error line of the server reaches the output of the run")
	assert.NotContains(t, result.Stderr, "ran-the-step", "the step does not start without its server")
}

func TestRun_ARunOnVersionsFrom2_0_0OnUsesAPrivateServerAndOlderRunsDoNot(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		version string
		private bool
	}{{"1.19.5", false}, {"1.99.99", false}, {"2.0.0", true}, {"2.2.5", true}, {"2.99.99", true}} {
		t.Run(tc.version, func(t *testing.T) {
			t.Parallel()

			script := "#!/bin/sh\n" + answersVersion(tc.version) + "echo \"args=$*\" >&2\ncat > /dev/null\ncat '" + absolute(t, "testdata/ok-2x.jsonl") + "'\n"
			result := scriptedRun(t, script, func(*agent.Spec) {})

			assert.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)
			assert.Equal(t, tc.private, strings.Contains(result.Stderr, "args=run --format json --server http://127.0.0.1:"), result.Stderr)
			assert.Equal(t, !tc.private, strings.Contains(result.Stderr, "args=run --format json\n"), result.Stderr)
		})
	}
}

func TestRun_TheRunnerSumsTheDollarsOfThe2xRecording(t *testing.T) {
	t.Parallel()

	script := "#!/bin/sh\n" + answersVersion("2.2.5") + "cat > /dev/null\ncat '" + absolute(t, "testdata/ok-2x.jsonl") + "'\n"
	result := scriptedRun(t, script, func(s *agent.Spec) { s.MaxBudget = 1 })

	assert.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)
	assert.InDelta(t, 0.0020401, result.Streamed, 1e-12)
}

func TestRun_TheRunnerAddsTheStreamedDollarsOfTheReplay(t *testing.T) {
	t.Parallel()

	result, out := run(t, func(s *agent.Spec) { s.MaxBudget = 1 })

	assert.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)
	assert.InDelta(t, 0.000046, result.Streamed, 1e-12)
	assert.Len(t, strings.Split(strings.TrimSpace(out), "\n"), 6)
}

func TestRun_AStreamedCostAboveTheCapEndsTheRunAsABudgetCap(t *testing.T) {
	t.Parallel()

	result, _ := run(t, func(s *agent.Spec) { s.MaxBudget = 0.00003 })

	assert.Equal(t, agent.OutcomeBudgetCap, result.Outcome, result.Note)
}

// replaying writes a fake opencode that answers --version and replays a fixture.
func replaying(fixture, version string) string {
	return "#!/bin/sh\n" + answersVersion(version) + "cat > /dev/null\ncat '" + fixture + "'\n"
}

func scriptedRun(t *testing.T, script string, change func(*agent.Spec)) agent.Result {
	t.Helper()

	return scriptedRunOf(t, agent.Runner{}, script, change)
}

func scriptedRunOf(t *testing.T, runner agent.Runner, script string, change func(*agent.Spec)) agent.Result {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(dir, "opencode"), script))

	spec := agent.Spec{
		Adapter: opencode.New(), Runner: model.Runner{Name: "r", Agent: opencode.Name, ConfigDir: dir}, ConfigFolder: dir,
		Dir: dir, Prompt: "go", Env: map[string]string{"PATH": dir + ":/bin:/usr/bin"},
	}
	change(&spec)

	return runner.Run(context.Background(), spec)
}

func absolute(t *testing.T, name string) string {
	t.Helper()

	path, err := filepath.Abs(name)
	require.NoError(t, err)

	return path
}

func TestRun_ARunNeedsAnOpenCodeVersionFrom1_19_5UpToBut3_0_0OnEveryPath(t *testing.T) {
	t.Parallel()

	versions := []struct {
		version string
		starts  bool
	}{
		{"1.19.4", false}, {"1.19.5", true}, {"1.19.6", true}, {"1.99.99", true}, {"2.0.0", true}, {"2.2.5", true}, {"2.99.99", true}, {"3.0.0", false}, {"3.0.1", false},
	}

	for _, tc := range versions {
		t.Run(tc.version, func(t *testing.T) {
			t.Parallel()

			result := scriptedRun(t, replaying(absolute(t, "testdata/ok.jsonl"), tc.version), func(*agent.Spec) {})

			if tc.starts {
				assert.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)

				return
			}

			assert.Equal(t, agent.OutcomeNotStarted, result.Outcome)
			assert.Contains(t, result.Note, "opencode is at version "+tc.version)
			assert.Contains(t, result.Note, "It supports 1.19.5 up to but not including 3.0.0")
		})
	}
}

func TestRun_ARunWhoseVersionCannotBeReadDoesNotStart(t *testing.T) {
	t.Parallel()

	result := scriptedRun(t, replaying(absolute(t, "testdata/ok.jsonl"), "next"), func(*agent.Spec) {})

	assert.Equal(t, agent.OutcomeNotStarted, result.Outcome)
	assert.Contains(t, result.Note, "1.19.5 up to but not including 3.0.0")
}

func TestRun_ARunThatSetsNoTimeoutEndsAtTheProfileLimitAndNamesIt(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(dir, "opencode"), "#!/bin/sh\n"+answersVersion("1.19.5")+"cat > /dev/null\nsleep 30\n"))

	var limit time.Duration

	result := agent.Runner{Version: func(context.Context, []string, []string) (string, error) { return "1.19.5", nil }, AfterFunc: func(d time.Duration, fire func()) agent.Timer {
		limit = d

		return time.AfterFunc(20*time.Millisecond, fire)
	}}.Run(context.Background(), agent.Spec{
		Adapter: opencode.New(), Runner: model.Runner{Name: "r", Agent: opencode.Name, ConfigDir: dir}, ConfigFolder: dir,
		Dir: dir, Prompt: "p", Env: map[string]string{"PATH": dir + ":/bin:/usr/bin"},
	})

	assert.Equal(t, time.Hour, limit)
	assert.Equal(t, agent.OutcomeTimedOut, result.Outcome)
	assert.Contains(t, result.Note, "its total limit of 1h0m0s")
	assert.NotContains(t, result.Note, "quota")
}

func TestProfile_PinsTheRecordedVersionAndRefusesWhatItCannotProve(t *testing.T) {
	t.Parallel()

	p := opencode.New().Profile()

	assert.Equal(t, "1.19.5", p.SupportedFrom)
	assert.Equal(t, "3.0.0", p.SupportedBefore)
	assert.Equal(t, time.Hour, p.DefaultTimeout)
}

func TestProfile_OpenCodeHasNoSkillLine(t *testing.T) {
	t.Parallel()

	assert.Nil(t, opencode.New().Profile().SkillLine, "OpenCode has no line that loads a skill before the first turn, so a step with the skill keyword does not start on it")
}
