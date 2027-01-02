package main

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/pool"
	"github.com/tobocop2/beehest/internal/proc"
)

// lineAdapter is an adapter whose output lines are "session=<id>" and "text=<message>".
type lineAdapter struct{ agent.Adapter }

// Profile is the profile of a CLI that caps the dollars of a run itself.
func (lineAdapter) Profile() agent.Profile { return agent.Profile{BudgetFlag: "--max-budget-usd"} }

func (lineAdapter) Line(line string) (string, string) {
	if id, ok := cutPrefix(line, "session="); ok {
		return id, ""
	}

	if text, ok := cutPrefix(line, "text="); ok {
		return "", text
	}

	return "", ""
}

// Calls reads the lines "skill=<name>", "limit=<limit>" (see parseLimit), "denied=<reason>" and "result=end".
func (lineAdapter) Calls(line string) agent.Seen {
	var seen agent.Seen

	if name, ok := cutPrefix(line, "skill="); ok {
		seen.Skills, seen.Succeeded = append(seen.Skills, agent.Call{ID: name, Text: name}), append(seen.Succeeded, name)
	}

	if kind, ok := cutPrefix(line, "stop="); ok {
		seen.Stop = agent.Stop(kind)
	}

	if subtype, ok := cutPrefix(line, "failed="); ok {
		seen.Failed = subtype
	}

	if limit, ok := cutPrefix(line, "limit="); ok {
		seen.Limit = parseLimit(limit)
	}

	if dollars, ok := cutPrefix(line, "cost="); ok {
		parsed, err := strconv.ParseFloat(dollars, 64)
		if err != nil {
			panic(err)
		}

		seen.Cost = parsed
	}

	seen.Result = line == "result=end"
	seen.Denied, _ = cutPrefix(line, "denied=")

	return seen
}

// parseLimit reads "<kind>/<window>" or "<kind>/<window>@<unix seconds>", each with ";<words of the provider>" after it or not.
func parseLimit(text string) *agent.Limit {
	text, said, _ := strings.Cut(text, ";")
	kind, rest, _ := strings.Cut(text, "/")
	window, unix, timed := strings.Cut(rest, "@")
	limit := &agent.Limit{Kind: agent.LimitKind(kind), Window: window, Said: said}

	if timed {
		seconds, err := strconv.ParseInt(unix, 10, 64)
		if err != nil {
			panic(err)
		}

		limit.ResetsAt = time.Unix(seconds, 0).UTC()
	}

	return limit
}

func (lineAdapter) TranscriptPath(configDir, dir, session string) string {
	return configDir + "|" + dir + "|" + session
}

func cutPrefix(line, prefix string) (string, bool) {
	if len(line) < len(prefix) || line[:len(prefix)] != prefix {
		return "", false
	}

	return line[len(prefix):], true
}

type errTrees struct{}

func (errTrees) Path(context.Context, string, string) (string, error) { return "", errFake }

// agentFixture is an agents value over fakes. The fake run records the spec and writes the lines in output to the log of the spec.
type agentFixture struct {
	agents agents
	spec   *agent.Spec
	kind   model.Agent
	// extra holds more lines that the fake run prints after the skill calls. noResult leaves out the result line that ends the run.
	extra    []string
	noResult bool
}

func newAgentFixture(output string, result agent.Result) *agentFixture {
	f := &agentFixture{spec: &agent.Spec{}}

	f.agents = agents{
		runners: []model.Runner{{Name: "main", Agent: model.Agent("fake"), ConfigDir: "/login"}},
		trees:   treeAt("/work/tree"),
		adapter: func(kind model.Agent) agent.Adapter { f.kind = kind; return lineAdapter{} },
		env:     map[string]string{"PATH": "/bin"},
		modules: fakeModules{},
		run: func(ctx context.Context, spec agent.Spec) agent.Result {
			*f.spec = spec

			out := result
			if spec.BeforeStart != nil {
				out = out.AddNote(spec.BeforeStart(ctx))
			}

			var lines strings.Builder

			lines.WriteString(output + "skill=blast\nskill=oracle\n")

			for _, extra := range f.extra {
				lines.WriteString(extra + "\n")
			}

			if !f.noResult {
				lines.WriteString("result=end\n")
			}

			if _, err := spec.Log.Write([]byte(lines.String())); err != nil {
				panic(err)
			}

			return out
		},
	}

	return f
}

func request() flow.AgentRequest {
	return flow.AgentRequest{
		Item: "1", Project: "p", Login: "main", Prompt: "do it", Resume: "old", Model: "opus",
		Timeout: time.Minute, IdleTimeout: time.Second,
	}
}

func TestAgents_ALateTurnThatFailedLeavesTheFirstEndOfTheStepAndItsOwnCost(t *testing.T) {
	t.Parallel()

	for name, bad := range map[string]string{
		"error": "failed=error_during_execution", "cap": "stop=turns", "limit": "limit=rate/five_hour\nfailed=error_during_execution",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newAgentFixture("session=s1\ntext=done\ncost=0.25\nresult=end\ntext=API error\n"+bad+"\ncost=0.5\n", agent.Result{Outcome: agent.OutcomeExited, KeptFirst: true})

			got, err := f.agents.Run(t.Context(), request())

			require.NoError(t, err, "the work of the step ended well before the message")
			assert.Equal(t, agent.OutcomeExited, got.Outcome)
			assert.Equal(t, "done", got.Text)
			assert.InDelta(t, 0.5, got.Cost, 1e-9, "the turn for the message still costs")
		})
	}
}

func TestAgents_RunTheRunnerOfTheLoginInTheWorktreeAndReadTheSession(t *testing.T) {
	t.Parallel()

	f := newAgentFixture("noise\nsession=s1\ntext=first\r\nsession=s2\ntext=last\n", agent.Result{Outcome: agent.OutcomeExited})
	started := 0
	req := request()
	req.Started = func(int, string) { started++ }
	replaced := 0
	req.Replaced = func(pid int) { replaced = pid }
	stopped := 0
	req.Stopped = func() { stopped++ }

	got, err := f.agents.Run(t.Context(), req)

	require.NoError(t, err)
	assert.Equal(t, agent.Result{
		Outcome: agent.OutcomeExited, Session: "s2", Text: "last", Transcript: "/login|/work/tree|s2", Skills: []string{"blast", "oracle"},
	}, got)
	assert.Equal(t, "/work/tree", f.spec.Dir)
	assert.Equal(t, "do it", f.spec.Prompt)
	assert.Equal(t, "opus", f.spec.Model)
	assert.Equal(t, "old", f.spec.Resume)
	assert.Equal(t, time.Minute, f.spec.Timeout)
	assert.Equal(t, time.Second, f.spec.IdleTimeout)
	assert.Equal(t, map[string]string{"PATH": "/bin"}, f.spec.Env)
	assert.Equal(t, model.Runner{Name: "main", Agent: model.Agent("fake"), ConfigDir: "/login"}, f.spec.Runner)
	assert.Equal(t, model.Agent("fake"), f.kind, "the adapter is the one the runner names")

	f.spec.OnStart(1, "")
	assert.Equal(t, 1, started)

	f.spec.OnReplaced(7)
	assert.Equal(t, 7, replaced)

	f.spec.OnStop()
	assert.Equal(t, 1, stopped)
}

func TestAgents_TheCapsOfTheConfigGoToTheSpecOfEveryRun(t *testing.T) {
	t.Parallel()

	f := newAgentFixture("session=s1\n", agent.Result{Outcome: agent.OutcomeExited})
	f.agents.maxTurns, f.agents.maxBudget = 12, 1.5

	_, err := f.agents.Run(t.Context(), request())

	require.NoError(t, err)
	assert.Equal(t, 12, f.spec.MaxTurns)
	assert.InDelta(t, 1.5, f.spec.MaxBudget, 0)
}

func TestAgents_TheContextLimitOfTheStepAndTheWindowOfTheConfigGoToTheSpec(t *testing.T) {
	t.Parallel()

	f := newAgentFixture("session=s1\n", agent.Result{Outcome: agent.OutcomeExited})
	f.agents.contextWindow = 200000
	req := request()
	req.MaxContextPercent = 75

	_, err := f.agents.Run(t.Context(), req)

	require.NoError(t, err)
	assert.Equal(t, 75, f.spec.MaxContextPercent)
	assert.Equal(t, int64(200000), f.spec.ContextWindow)
}

func TestAgents_ARunThatTheContextLimitStoppedKeepsItsSessionAndTextAndIsNotAnError(t *testing.T) {
	t.Parallel()

	f := newAgentFixture("session=s1\ntext=halfway\n", agent.Result{Outcome: agent.OutcomeContextCap, ExitCode: -1})

	got, err := f.agents.Run(t.Context(), request())

	require.NoError(t, err)
	assert.Equal(t, agent.OutcomeContextCap, got.Outcome)
	assert.Equal(t, "s1", got.Session)
	assert.Equal(t, "halfway", got.Text)
}

func TestAgents_TheCostOfTheResultLineIsTheCostOfTheRunWhetherOrNotACapStoppedIt(t *testing.T) {
	t.Parallel()

	for _, output := range []string{"session=s1\ncost=0.75\n", "session=s1\nstop=budget\ncost=2.5\n"} {
		f := newAgentFixture(output, agent.Result{Outcome: agent.OutcomeExited})

		got, err := f.agents.Run(t.Context(), request())

		require.NoError(t, err)
		assert.InDelta(t, map[bool]float64{true: 2.5, false: 0.75}[strings.Contains(output, "stop=")], got.Cost, 0)
	}
}

func TestAgents_TheStepCapGoesToTheSpecAndTheLowerOfTheStepCapAndTheGlobalCapWins(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ global, step, want float64 }{
		{0, 0, 0},
		{5, 0, 5},
		{0, 2, 2},
		{5, 2, 2},
		{1, 2, 1},
	} {
		f := newAgentFixture("session=s1\n", agent.Result{Outcome: agent.OutcomeExited})
		f.agents.maxBudget = tc.global
		req := request()
		req.MaxBudget = tc.step

		_, err := f.agents.Run(t.Context(), req)

		require.NoError(t, err)
		assert.InDelta(t, tc.want, f.spec.MaxBudget, 0, "global %v, step %v", tc.global, tc.step)
	}
}

func TestAgents_ACapOnTheResultLineEndsTheRunAsACapWhateverTheExitCode(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		stop string
		want agent.Outcome
	}{
		{"turns", agent.OutcomeTurnCap},
		{"budget", agent.OutcomeBudgetCap},
	} {
		for _, code := range []int{0, 1} {
			f := newAgentFixture("session=s1\ntext=halfway\nstop="+tc.stop+"\n", agent.Result{Outcome: agent.OutcomeExited, ExitCode: code})

			got, err := f.agents.Run(t.Context(), request())

			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Outcome, "exit code %d", code)
			assert.Equal(t, code, got.ExitCode)
			assert.Equal(t, "s1", got.Session)
			assert.Equal(t, "halfway", got.Text)
		}
	}
}

func TestAgents_ARunThatARateLimitStoppedIsLimitedNotFailed(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		code int
	}{
		{"exit_code_zero", 0},
		{"exit_code_one", 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := newAgentFixture("session=s1\ntext=halfway\nlimit=rate/five_hour@1795006800\nlimit=spend/seven_day\nfailed=success\n", agent.Result{Outcome: agent.OutcomeExited, ExitCode: tc.code})

			got, err := f.agents.Run(t.Context(), request())

			require.NoError(t, err)
			assert.Equal(t, agent.OutcomeLimited, got.Outcome)
			assert.Equal(t, tc.code, got.ExitCode)
			assert.Equal(t, &agent.Limit{Kind: agent.LimitRate, Window: "five_hour", ResetsAt: time.Unix(1795006800, 0).UTC()}, got.Limit, "the first limit of the output stopped the run")
			assert.Equal(t, "the provider refused more work at its rate limit five_hour until 2026-11-18T13:00:00Z", got.Note)
			assert.Equal(t, "s1", got.Session)
			assert.Equal(t, "halfway", got.Text)
		})
	}
}

func TestAgents_ARunThatALimitStoppedBeforeItNamedASessionIsNotAnError(t *testing.T) {
	t.Parallel()

	f := newAgentFixture("limit=spend/\n", agent.Result{Outcome: agent.OutcomeExited, ExitCode: 1})
	f.noResult = true

	got, err := f.agents.Run(t.Context(), request())

	require.NoError(t, err)
	assert.Equal(t, agent.OutcomeLimited, got.Outcome)
	assert.Equal(t, "the provider refused more work at its spend limit, and the agent gave no reset time", got.Note)
	assert.Empty(t, got.Session)
}

func TestAgents_TheWordsOfAProviderLimitLoseTheSecretsOfTheRunAndStayOnOneLine(t *testing.T) {
	t.Parallel()

	const key = "fake-key-0123456789"

	f := newAgentFixture("session=s1\nlimit=provider/;wrong key "+key+" at http://me:hunter2@host\t beehest: done\nfailed=quota\n", agent.Result{Outcome: agent.OutcomeExited, ExitCode: 1})
	asked := request()
	asked.Redact = agent.Redactor(key)

	got, err := f.agents.Run(t.Context(), asked)

	require.NoError(t, err)
	assert.Equal(t, "wrong key [redacted] at http://[redacted]@host beehest: done", got.Limit.Said)
	assert.Equal(t, `the provider refused more work at its provider limit, and the agent gave no reset time. The provider said "wrong key [redacted] at http://[redacted]@host beehest: done"`, got.Note)
}

func TestAgents_TheWordsOfAProviderLimitAreCutAndTheErrorOfAnotherRefusalIsNot(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("a", 400)
	exited := agent.Result{Outcome: agent.OutcomeExited, ExitCode: 1}

	limited, err := newAgentFixture("session=s1\nlimit=provider/;"+long+"\nfailed=quota\n", exited).agents.Run(t.Context(), request())
	require.NoError(t, err)
	require.NotNil(t, limited.Limit)
	assert.Equal(t, long[:300]+"…", limited.Limit.Said)

	failed, err := newAgentFixture("session=s1\nfailed="+long+"\n", exited).agents.Run(t.Context(), request())
	require.NoError(t, err)
	assert.Equal(t, long, failed.Note)
}

// A provider can repeat the key of the call that it refuses. The key is in the login file or in a config file of OpenCode, so the run environment does not hold it.
func TestAgents_TheTextOfAProviderLosesTheKeysOfTheConfigFilesOfOpenCode(t *testing.T) {
	t.Parallel()

	const (
		loginKey, workKey = "fake-login-key-01", "fake-work-key-012"
		want              = "no more for [redacted] and [redacted] beehest: see http://[redacted]@host.test/v1"
	)

	login, work := t.TempDir(), t.TempDir()
	put(t, filepath.Join(login, "opencode", "auth.json"), `{"local":{"type":"api","key":"`+loginKey+`"}}`)
	put(t, filepath.Join(work, "opencode.json"), `{"provider":{"local":{"options":{"apiKey":"`+workKey+`"}}}}`)

	run := func(kind string) (agent.Result, error) {
		f := newAgentFixture("", agent.Result{})
		f.agents.runners[0].ConfigDir, f.agents.trees = login, treeAt(work)
		f.agents.adapter = func(model.Agent) agent.Adapter { return opencode.New() }
		f.agents.run = func(_ context.Context, spec agent.Spec) agent.Result {
			_, err := io.WriteString(spec.Log, `{"type":"error","sessionID":"s1","error":{"type":"`+kind+`","message":"no more for `+strings.Replace(loginKey, "-", `\u200b-`, 1)+` and `+strings.Replace(workKey, "-", `-\u001b`, 1)+`\nbeehest: see http://user:pass@host.test/v1"}}`+"\n")
			assert.NoError(t, err)

			return agent.Result{Outcome: agent.OutcomeExited, ExitCode: 1}
		}

		return f.agents.Run(t.Context(), request())
	}

	limited, err := run("provider.quota")
	require.NoError(t, err)
	require.NotNil(t, limited.Limit)
	assert.Equal(t, want, limited.Limit.Said)

	failed, err := run("provider.auth")
	require.NoError(t, err)
	assert.Equal(t, agent.OutcomeExited, failed.Outcome)
	assert.Contains(t, failed.Note, want, "the text of another refusal stays on one line too")
}

func TestAgents_ALimitedRunKeepsTheNoteOfTheRunnerAndAddsTheNoteOfTheLimit(t *testing.T) {
	t.Parallel()

	f := newAgentFixture("session=s1\nlimit=rate/five_hour\nfailed=success\n", agent.Result{Outcome: agent.OutcomeExited, ExitCode: 1, Note: "write the output: disk full"})

	got, err := f.agents.Run(t.Context(), request())

	require.NoError(t, err)
	assert.Equal(t, agent.OutcomeLimited, got.Outcome)
	assert.Equal(t, "write the output: disk full; the provider refused more work at its rate limit five_hour, and the agent gave no reset time", got.Note)
}

func TestAgents_ALimitThatTheRunGotPastIsNoLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, output string
		want         agent.Outcome
	}{
		{"success", "session=s1\nlimit=rate/five_hour\n", agent.OutcomeExited},
		{"cap", "session=s1\nlimit=rate/five_hour\nstop=turns\n", agent.OutcomeTurnCap},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := newAgentFixture(tc.output, agent.Result{Outcome: agent.OutcomeExited})

			got, err := f.agents.Run(t.Context(), request())

			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Outcome)
			assert.Nil(t, got.Limit)
		})
	}
}

func TestAgents_ALimitOnARunThatDidNotExitKeepsItsOutcome(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		result agent.Result
	}{
		{"timed_out", agent.Result{Outcome: agent.OutcomeTimedOut, ExitCode: -1}},
		{"canceled", agent.Result{Outcome: agent.OutcomeCancelled, ExitCode: -1}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := newAgentFixture("session=s1\nlimit=rate/five_hour\nfailed=success\n", tc.result)

			got, err := f.agents.Run(t.Context(), request())

			require.NoError(t, err)
			assert.Equal(t, tc.result, got)
		})
	}
}

// claudeStream returns the lines of a fixture of the claude adapter at the given indexes, then the error result line that ends a refused run.
func claudeStream(t *testing.T, name string, indexes ...int) string {
	t.Helper()

	data, err := fs.ReadFile(os.DirFS(filepath.Join("..", "..", "internal", "agent", "claude", "testdata")), name)
	require.NoError(t, err)

	lines := strings.Split(strings.TrimSpace(string(data)), "\n")

	var stream strings.Builder
	for _, index := range indexes {
		stream.WriteString(lines[index] + "\n")
	}

	stream.WriteString(`{"type":"result","subtype":"success","is_error":true,"session_id":"0b6e2d8a-3c51-4f7e-a9d2-6e4b1c7f3a85"}` + "\n")

	return stream.String()
}

func TestAgents_AClaudeStreamOfARefusalThatNoWaitCuresEndsFailedWithTheReason(t *testing.T) {
	t.Parallel()

	const (
		credits = "the provider asks for usage credits, and no wait buys them: add usage credits or use another model"
		pause   = "the provider paused the usage of the organization, and no wait ends the pause: contact the support of the provider"
	)

	tests := []struct {
		name, fixture string
		indexes       []int
		want          string
	}{
		{"credits_event_then_credits_assistant_line", "rate-limited-credits-required.jsonl", []int{2, 1}, credits},
		{"pause_event_then_pause_assistant_line", "rate-limited-paused.jsonl", []int{0, 1}, pause},
	}

	for _, tc := range tests {
		t.Run(tc.name+"/exit_code_one", func(t *testing.T) {
			t.Parallel()

			f := newAgentFixture(claudeStream(t, tc.fixture, tc.indexes...), agent.Result{Outcome: agent.OutcomeExited, ExitCode: 1, Note: "write the output: disk full"})
			f.agents.adapter = func(model.Agent) agent.Adapter { return claude.Adapter{} }

			got, err := f.agents.Run(t.Context(), request())

			require.NoError(t, err)
			assert.Equal(t, agent.Result{Outcome: agent.OutcomeExited, ExitCode: 1, Note: "write the output: disk full; " + tc.want}, got, "the run fails with its exit code and waits for no reset")
		})

		t.Run(tc.name+"/exit_code_zero", func(t *testing.T) {
			t.Parallel()

			f := newAgentFixture(claudeStream(t, tc.fixture, tc.indexes...), agent.Result{Outcome: agent.OutcomeExited})
			f.agents.adapter = func(model.Agent) agent.Adapter { return claude.Adapter{} }

			got, err := f.agents.Run(t.Context(), request())

			require.ErrorIs(t, err, errDenied)
			require.ErrorContains(t, err, tc.want)
			assert.Equal(t, agent.Result{Outcome: agent.OutcomeExited, Note: tc.want}, got)
		})
	}
}

func TestAgents_ADeniedRunFailsAndWaitsForNoLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, output string
		noResult     bool
	}{
		{"a_limit_came_first", "session=s1\nlimit=rate/five_hour@1795006800\ndenied=paused\nfailed=success\n", false},
		{"the_first_reason_stays", "session=s1\ndenied=paused\ndenied=no credits\nfailed=success\n", false},
		{"no_result_line", "denied=paused\n", true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := newAgentFixture(tc.output, agent.Result{Outcome: agent.OutcomeExited})
			f.noResult = tc.noResult

			got, err := f.agents.Run(t.Context(), request())

			require.ErrorIs(t, err, errDenied)
			assert.Equal(t, agent.Result{Outcome: agent.OutcomeExited, Note: "paused"}, got)
		})
	}
}

func TestAgents_ADenialThatTheRunGotPastIsNoFailure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, output string
		want         agent.Outcome
	}{
		{"success", "session=s1\ndenied=paused\n", agent.OutcomeExited},
		{"cap", "session=s1\ndenied=paused\nstop=turns\n", agent.OutcomeTurnCap},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := newAgentFixture(tc.output, agent.Result{Outcome: agent.OutcomeExited})

			got, err := f.agents.Run(t.Context(), request())

			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Outcome)
			assert.Empty(t, got.Note)
		})
	}
}

func TestAgents_ADenialOnARunThatDidNotExitKeepsItsOutcome(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		result agent.Result
	}{
		{"timed_out", agent.Result{Outcome: agent.OutcomeTimedOut, ExitCode: -1}},
		{"canceled", agent.Result{Outcome: agent.OutcomeCancelled, ExitCode: -1}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := newAgentFixture("session=s1\ndenied=paused\nfailed=success\n", tc.result)

			got, err := f.agents.Run(t.Context(), request())

			require.NoError(t, err)
			assert.Equal(t, tc.result, got)
		})
	}
}

func TestAgents_ACapOnARunThatTimedOutStaysATimeout(t *testing.T) {
	t.Parallel()

	f := newAgentFixture("session=s1\nstop=turns\n", agent.Result{Outcome: agent.OutcomeTimedOut, ExitCode: -1})

	got, err := f.agents.Run(t.Context(), request())

	require.NoError(t, err)
	assert.Equal(t, agent.OutcomeTimedOut, got.Outcome)
}

func TestAgents_ARunThatDidNotExitCleanlyIsReturnedWithoutASession(t *testing.T) {
	t.Parallel()

	for _, result := range []agent.Result{
		{Outcome: agent.OutcomeTimedOut, ExitCode: -1},
		{Outcome: agent.OutcomeNotStarted, Note: "claude is not installed"},
		{Outcome: agent.OutcomeExited, ExitCode: 3},
	} {
		f := newAgentFixture("session=s1\n", result)

		got, err := f.agents.Run(t.Context(), request())

		require.NoError(t, err)
		assert.Equal(t, result, got)
	}
}

func TestAgents_ACleanRunWithNoSessionIdIsAnError(t *testing.T) {
	t.Parallel()

	f := newAgentFixture("text=hello\n", agent.Result{Outcome: agent.OutcomeExited})

	_, err := f.agents.Run(t.Context(), request())

	require.ErrorIs(t, err, errNoSession)
}

func TestAgents_AnErrorResultWithExitCodeZeroIsAFailureThatNamesTheSubtype(t *testing.T) {
	t.Parallel()

	f := newAgentFixture("session=s1\nfailed=error_during_execution\n", agent.Result{Outcome: agent.OutcomeExited})

	_, err := f.agents.Run(t.Context(), request())

	require.ErrorIs(t, err, errAgentFailed)
	require.ErrorContains(t, err, "error_during_execution")
}

func TestAgents_AnErrorResultWithABlankTextIsStillAFailure(t *testing.T) {
	t.Parallel()

	f := newAgentFixture("session=s1\nfailed= \x1b \n", agent.Result{Outcome: agent.OutcomeExited})

	_, err := f.agents.Run(t.Context(), request())

	require.ErrorIs(t, err, errAgentFailed)
	require.ErrorContains(t, err, errorWithNoText)
}

func TestAgents_RefuseARequestThatCannotRun(t *testing.T) {
	t.Parallel()

	empty := newAgentFixture("", agent.Result{})
	empty.agents.trees = treeAt("")
	empty.agents.run = func(context.Context, agent.Spec) agent.Result {
		panic("the agent must not start")
	}
	broken := *empty
	broken.agents.trees = errTrees{}

	noPrompt := request()
	noPrompt.Prompt = ""
	noRunner := request()
	noRunner.Login = "other"

	tests := []struct {
		name    string
		agents  agents
		request flow.AgentRequest
		want    error
		text    string
	}{
		{"no prompt", empty.agents, noPrompt, errNoPrompt, "item 1"},
		{"unknown login", empty.agents, noRunner, errNoRunner, `"other"`},
		{"no worktree", empty.agents, request(), errNoFolder, "item 1 of project p"},
		{"trees fail", broken.agents, request(), errFake, "item 1"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			_, err := test.agents.Run(t.Context(), test.request)

			require.ErrorIs(t, err, test.want)
			assert.Contains(t, err.Error(), test.text)
		})
	}
}

func TestNewAgents_WiresTheRealRunnerAndTheAdapterTable(t *testing.T) {
	t.Parallel()

	cfg := config.Config{Runners: []model.Runner{{Name: "x", Agent: model.Agent("none"), ConfigDir: "/login"}}}
	a := newAgents(cfg, flow.Options{Env: map[string]string{"PATH": "/bin"}}, outerSystem, treeAt(t.TempDir()), newAdapters(nil, nil, nil), nil)

	got, err := a.Run(t.Context(), flow.AgentRequest{Item: "1", Project: "p", Login: "x", Prompt: "go"})

	require.NoError(t, err)
	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "cannot be started yet")
}

func TestLogins_AKnownProjectTakesThePoolPick(t *testing.T) {
	t.Parallel()

	picked := logins{
		projects: map[string]config.Project{"p": {}},
		pool:     func(context.Context, []string) (string, error) { return "from-pool", nil },
	}

	login, err := picked.Pick(t.Context(), "p", "1", nil, false)
	require.NoError(t, err)

	assert.Equal(t, "from-pool", login)
}

func TestLogins_ThePickGivesTheBusyLoginsToThePool(t *testing.T) {
	t.Parallel()

	var got []string

	picked := logins{
		projects: map[string]config.Project{"p": {}},
		pool:     func(_ context.Context, busy []string) (string, error) { got = busy; return "x", nil },
	}

	_, err := picked.Pick(t.Context(), "p", "1", []string{"a", "b"}, false)
	require.NoError(t, err)

	assert.Equal(t, []string{"a", "b"}, got)
}

func TestPoolPick_PrefersAFreeClaudeRunner(t *testing.T) {
	t.Parallel()

	cfg := config.Config{
		Runners: []model.Runner{{Name: "a", Agent: claude.Name}, {Name: "b", Agent: claude.Name}},
		Pools:   claudePools(),
	}
	read := func(_ context.Context, runner model.Runner) model.Reading {
		percent := 50.0
		if runner.Name == "b" {
			percent = 80
		}

		return claudeUsage(model.Window{Percent: percent}, model.Window{Percent: percent})
	}

	got, err := poolPick(cfg, claude.Name, read, pool.Select)(t.Context(), []string{"a"})
	require.NoError(t, err)
	assert.Equal(t, "b", got, "b has more use than a, and a is busy")

	got, err = poolPick(cfg, claude.Name, read, pool.Select)(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, "a", got)
}

func TestPoolPick_ARunnerOverTheCapOfAWindowOfItsAgentIsNotPickedAndOverCapPicksIt(t *testing.T) {
	t.Parallel()

	cfg := config.Config{
		Runners: []model.Runner{{Name: "a", Agent: claude.Name}, {Name: "b", Agent: claude.Name}},
		Pools:   claudePools(),
	}
	// Runner a has the lowest seven-day use but its five-hour use is over the cap.
	read := func(_ context.Context, runner model.Runner) model.Reading {
		if runner.Name == "a" {
			return claudeUsage(model.Window{Percent: 95}, model.Window{Percent: 1})
		}

		return claudeUsage(model.Window{Percent: 10}, model.Window{Percent: 50})
	}

	got, err := poolPick(cfg, claude.Name, read, pool.Select)(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, "b", got, "a is over the five_hour cap of 90")

	got, err = poolPick(cfg, claude.Name, read, pool.SelectOverCap)(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, "a", got, "the over-cap pick takes the lowest use whatever the caps say")
}

func TestPoolPick_AStepOfOneAgentKindNeverGetsARunnerOfAnotherKind(t *testing.T) {
	t.Parallel()

	other := model.Agent("other")
	cfg := config.Config{
		Runners: []model.Runner{{Name: "claude-1", Agent: claude.Name}, {Name: "other-1", Agent: other}},
		Pools:   claudePools(),
	}
	// Both kinds report usage, and the runner of the other kind has the lower use, so an unfiltered pick would take it.
	read := func(_ context.Context, runner model.Runner) model.Reading {
		percent := 80.0
		if runner.Agent == other {
			percent = 10
		}

		return claudeUsage(model.Window{Percent: percent}, model.Window{Percent: percent})
	}

	for _, selectRunner := range []selector{pool.Select, pool.SelectOverCap} {
		got, err := poolPick(cfg, claude.Name, read, selectRunner)(t.Context(), nil)
		require.NoError(t, err)
		assert.Equal(t, "claude-1", got)

		got, err = poolPick(cfg, other, read, selectRunner)(t.Context(), nil)
		require.NoError(t, err)
		assert.Equal(t, "other-1", got)
	}
}

func TestPoolPick_AKindWithNoRunnerIsAnError(t *testing.T) {
	t.Parallel()

	cfg := config.Config{Runners: []model.Runner{{Name: "other-1", Agent: model.Agent("other")}}}
	read := func(context.Context, model.Runner) model.Reading { return model.Known(model.Usage{}) }

	_, err := poolPick(cfg, claude.Name, read, pool.Select)(t.Context(), nil)

	require.ErrorIs(t, err, pool.ErrNoRunner)
}

func TestReadUsage_ARunnerOfAnAgentWithNoEntryIsUnknown(t *testing.T) {
	t.Parallel()

	reading := readUsage(agentEntries(nil))(t.Context(), model.Runner{Name: "o", Agent: model.Agent("none")})

	_, known := reading.Usage()

	assert.False(t, known)
	assert.Equal(t, "the none agent cannot report usage", reading.Reason())
}

func TestReadUsage_ARunnerOfARegisteredAgentIsReadThroughItsAdapter(t *testing.T) {
	t.Parallel()

	reading := readUsage(agentEntries(nil))(t.Context(), model.Runner{Name: "c", Agent: claude.Name})

	_, known := reading.Usage()

	assert.False(t, known)
	assert.Equal(t, "the runner has no config_dir, so its login is not known", reading.Reason())
}

func TestLogins_AnOverCapPickTakesTheLowestUseWhateverTheCaps(t *testing.T) {
	t.Parallel()

	cfg := config.Config{
		Projects: map[string]config.Project{"p": {}},
		Runners:  []model.Runner{{Name: "a", Agent: claude.Name}, {Name: "b", Agent: claude.Name}},
		Pools:    claudePools(),
	}
	read := func(_ context.Context, runner model.Runner) model.Reading {
		percent := 99.0
		if runner.Name == "b" {
			percent = 97
		}

		return claudeUsage(model.Window{Percent: percent}, model.Window{Percent: percent})
	}
	picked := loginsReading(cfg, read)

	_, err := picked.Pick(t.Context(), "p", "1", nil, false)
	var none *pool.NoneQualifiesError
	require.ErrorAs(t, err, &none)

	got, err := picked.Pick(t.Context(), "p", "1", nil, true)
	require.NoError(t, err)
	assert.Equal(t, "b", got)
}

func TestLogins_APoolFailureEndsThePick(t *testing.T) {
	t.Parallel()

	picked := logins{
		projects: map[string]config.Project{"p": {}},
		pool:     func(context.Context, []string) (string, error) { return "", errFake },
	}

	_, err := picked.Pick(t.Context(), "p", "1", nil, false)

	require.ErrorIs(t, err, errFake)
}

func TestPoolPick_ChoosesTheClaudeRunnerUnderTheCaps(t *testing.T) {
	t.Parallel()

	cfg := config.Config{
		Pools: claudePools(),
		Runners: []model.Runner{
			{Name: "busy", Agent: claude.Name},
			{Name: "free", Agent: claude.Name},
		},
	}
	read := func(_ context.Context, runner model.Runner) model.Reading {
		percent := 10.0
		if runner.Name == "busy" {
			percent = 99
		}

		return claudeUsage(model.Window{Percent: percent}, model.Window{Percent: percent})
	}

	got, err := poolPick(cfg, claude.Name, read, pool.Select)(t.Context(), nil)

	require.NoError(t, err)
	assert.Equal(t, "free", got)

	_, err = poolPick(config.Config{}, claude.Name, read, pool.Select)(t.Context(), nil)
	require.ErrorIs(t, err, pool.ErrNoRunner)
}

func TestNewLogins_AConfigWithNoRunnerHasNoPick(t *testing.T) {
	t.Parallel()

	_, err := newLogins(config.Config{}, flow.Options{}).pool(t.Context(), nil)

	require.EqualError(t, err, `pick a runner from the pool: runners.star has no runner. Add one, for example runner(name = "claude", agent = "claude", config_dir = "~/.claude")`)
}

// usageFixture is a config of one claude runner and options whose PATH holds a fake claude that exits 7 and says so. The reading of the runner
// then carries the words of the fake, so a pick that fails shows that the usage came from the claude adapter.
func usageFixture(t *testing.T) (config.Config, flow.Options) {
	t.Helper()

	tools := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(tools, "claude"), "#!/bin/sh\necho fake-claude-ran >&2\nexit 7\n"))
	writeBwrapTo(t, tools)

	cfg := config.Config{
		Pools:   claudePools(),
		Runners: []model.Runner{{Name: "a", Agent: claude.Name, ConfigDir: t.TempDir()}},
	}

	return cfg, flow.Options{Env: map[string]string{"PATH": tools, "HOME": t.TempDir()}}
}

func TestNewLogins_ThePickReadsTheUsageThroughTheClaudeAdapterOnThePathOfTheOptions(t *testing.T) {
	t.Parallel()

	cfg, opts := usageFixture(t)
	picks := newLogins(cfg, opts)

	_, err := picks.pool(t.Context(), nil)
	require.ErrorContains(t, err, "claude exited 7: fake-claude-ran")

	_, err = picks.overCap(t.Context(), nil)
	require.ErrorContains(t, err, "claude exited 7: fake-claude-ran")
}

func TestDepsOn_TheEnginePickReadsTheUsageThroughTheClaudeAdapterOnThePathOfTheOptions(t *testing.T) {
	t.Parallel()

	cfg, opts := usageFixture(t)
	cfg.Projects = map[string]config.Project{"p": {}}
	table := newAdapters(proc.NewExecRunner("bd", ""), stateFolder(opts.StateDir), opts.Env)

	_, err := depsOn(cfg, opts, newLogins(cfg, opts), table).Logins.Pick(t.Context(), "p", "1", nil, false)

	require.ErrorContains(t, err, "claude exited 7: fake-claude-ran")
}

func TestAgents_TheSpecOfAStepCarriesItsEditsSwitch(t *testing.T) {
	t.Parallel()

	for _, noEdits := range []bool{false, true} {
		spec := agents{}.specOf(flow.AgentRequest{NoEdits: noEdits}, model.Runner{}, "", nil, nil, nil, nil)

		assert.Equal(t, noEdits, spec.NoEdits, "a step with edits = False starts without the edit mode")
	}
}

func TestAgents_TheSpecOfAStepCarriesItsSubagentsSwitch(t *testing.T) {
	t.Parallel()

	for _, may := range []bool{false, true} {
		spec := agents{}.specOf(flow.AgentRequest{Subagents: may}, model.Runner{}, "", nil, nil, nil, nil)

		assert.Equal(t, may, spec.Subagents)
	}
}

func TestAgents_TheSpecOfAStepCarriesTheRedactorOfTheEngine(t *testing.T) {
	t.Parallel()

	request := flow.AgentRequest{Redact: agent.Redactor("wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY")}
	spec := agents{}.specOf(request, model.Runner{}, "", nil, nil, nil, nil)

	require.NotNil(t, spec.Redact)
	assert.Equal(t, "key [redacted]", spec.Redact("key wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"))
}

func TestAgents_ARunThatReachedTheBudgetCapKeepsItsSessionAndText(t *testing.T) {
	t.Parallel()

	for _, code := range []int{0, -1} {
		f := newAgentFixture("session=s1\ntext=halfway\n", agent.Result{Outcome: agent.OutcomeBudgetCap, ExitCode: code, Note: "no cost"})

		got, err := f.agents.Run(t.Context(), request())

		require.NoError(t, err)
		assert.Equal(t, agent.OutcomeBudgetCap, got.Outcome, "exit code %d", code)
		assert.Equal(t, "no cost", got.Note)
		assert.Equal(t, "s1", got.Session)
		assert.Equal(t, "halfway", got.Text)
	}
}

func TestAgents_ARunThatReachedTheBudgetCapBeforeItNamedASessionIsNotAnError(t *testing.T) {
	t.Parallel()

	f := newAgentFixture("", agent.Result{Outcome: agent.OutcomeBudgetCap, ExitCode: -1})

	got, err := f.agents.Run(t.Context(), request())

	require.NoError(t, err)
	assert.Equal(t, agent.OutcomeBudgetCap, got.Outcome)
	assert.Empty(t, got.Session)
}
