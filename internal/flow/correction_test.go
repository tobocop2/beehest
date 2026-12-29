package flow

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

const (
	badVerdict   = "verdict: ok"
	notAnObject  = "is not a JSON object"
	verdictTwice = `outputs = ["verdict"], output_tries = 2, `
)

// agentStart is what one start of a fake agent got: its request, the text of the output file and the dollars that the run holds for the session that it goes on.
type agentStart struct {
	request AgentRequest
	file    string
	paid    float64
}

// starts records the starts of the fake agent of a rig.
type starts struct {
	mu   sync.Mutex
	seen []agentStart
}

func (s *starts) all() []agentStart {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]agentStart(nil), s.seen...)
}

// take records a start and returns its number, from 1.
func (s *starts) take(request AgentRequest) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	found := agentStart{request: request}

	if raw, err := os.ReadFile(request.OutputFile); err == nil {
		found.file = string(raw)
	}

	if request.Lost != nil {
		found.paid = request.Paid(request.Lost.Session)
	}

	s.seen = append(s.seen, found)

	return len(s.seen)
}

// answers makes start number n write bodies[n-1] to its output file and end with ends[n-1]. A later start takes the last of each. An empty body writes nothing.
func (r *agentRig) answers(bodies []string, ends ...agent.Result) *starts {
	record := &starts{}

	r.h.agents.result = func(request AgentRequest) agent.Result {
		n := record.take(request)
		if body := bodies[min(n, len(bodies))-1]; body != "" {
			r.put(outputPath(request.Prompt), body)
		}

		return ends[min(n, len(ends))-1]
	}

	return record
}

func showVerdict(more string) string {
	return bodyFlow("a = " + agentCallText(more) + `command(run = ["show", a.verdict])` + "\n")
}

func TestCorrection_ARefusedFileIsCorrectedInTheSameSession(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ body, reason string }{
		"not json":         {badVerdict, notAnObject},
		"a missing output": {`{"other":"x"}`, `did not write the output "verdict"`},
		"a list":           {`{"verdict":["ok"]}`, `the output "verdict" must be a string. Put a list or an object into the string as JSON text`},
		"no file":          {"", noFile},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			record := rig.answers([]string{c.body, goodVerdict}, costing(1))

			_, err := rig.run(t, showVerdict(verdictTwice), againPrompt)

			require.NoError(t, err)
			assert.Equal(t, []string{"show ok"}, rig.h.commands.ran())

			seen := record.all()
			require.Len(t, seen, 2)
			assert.Nil(t, seen[0].request.Lost)

			lost := seen[1].request.Lost
			require.NotNil(t, lost)
			assert.Equal(t, "sess-1", lost.Session)

			for _, text := range []string{lost.Continue, lost.Note} {
				assert.Contains(t, text, c.reason)
				assert.Contains(t, text, seen[1].request.OutputFile)
				assertClaimsNoWork(t, text)
			}

			assert.Equal(t, c.body, seen[1].file, "the refused file is there to correct")
			assert.InDelta(t, 1, seen[1].paid, 0, "the session holds the cost of the refused run")
			assert.Equal(t, seen[0].request.Prompt, seen[1].request.Prompt)
			assert.Equal(t, seen[0].request.Login, seen[1].request.Login)
			assert.Equal(t, seen[0].request.Model, seen[1].request.Model)
		})
	}
}

// assertClaimsNoWork holds a correction to what beehest knows: it does not know whether the run before it did the work.
func assertClaimsNoWork(t *testing.T, text string) {
	t.Helper()

	assert.Contains(t, text, "If the work of the step is complete, correct the file only. If it is not, complete the work, then write the file.")
	assert.Contains(t, text, "An empty diff does not show that the work is complete.")
	assert.NotContains(t, text, "did the work")
	assert.NotContains(t, text, "do not do the step again")
}

func TestCorrection_AReadOnlyStepWithNoFileIsNotToldThatItsWorkIsDone(t *testing.T) {
	t.Parallel()

	silent := costing(1)
	silent.Session = ""

	for name, c := range map[string]struct {
		end     agent.Result
		resumed bool
	}{
		"resumed session": {costing(1), true},
		"new agent":       {silent, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			record := rig.answers([]string{"", goodVerdict}, c.end)

			_, err := rig.run(t, showVerdict(verdictTwice+`edits = False, `), againPrompt)
			require.NoError(t, err)

			seen := record.all()
			require.Len(t, seen, 2)

			text := seen[1].request.Prompt
			if c.resumed {
				require.NotNil(t, seen[1].request.Lost)
				text = seen[1].request.Lost.Continue
			}

			assert.Contains(t, text, noFile)
			assertClaimsNoWork(t, text)
		})
	}
}

func TestCorrection_ARefusalAdvisesNoListTextForNothingToReport(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	record := rig.answers([]string{`{"verdict":[]}`, goodVerdict}, costing(1))

	_, err := rig.run(t, showVerdict(verdictTwice), againPrompt)
	require.NoError(t, err)

	text := record.all()[1].request.Lost.Continue
	assert.Contains(t, text, "Where the step asks for an empty text when you have nothing, write an empty text")
	assert.NotContains(t, text, "[]")
}

func TestCorrection_AResumeAfterRefusedEditsStartsANewAgent(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	denied := costing(1)
	denied.Denials = []agent.Denial{{Tool: "Edit", Target: filepath.Join(rig.dir, "a.go"), Edit: true}}
	record := rig.answers([]string{badVerdict, "", goodVerdict}, costing(1), denied, costing(1))
	engine, client := rig.failedOnce(t, showVerdict(verdictTwice), againPrompt, "refused")

	_, err := resumeAndJoin(t, engine, client)
	require.NoError(t, err)

	seen := record.all()
	require.Len(t, seen, 3)
	assert.Nil(t, seen[2].request.Lost)
	assert.Equal(t, seen[0].request.Prompt, seen[2].request.Prompt)
}

func TestCorrection_ALongReasonIsCutAndSaysSo(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)

	var shown lockedBuffer

	rig.h.opts.Progress = &shown
	// The reason names the property that the schema refuses, so the agent sets its length.
	long := `{"verdict":{"` + strings.Repeat("x", 100_000) + `":1}}`
	record := rig.answers([]string{long}, costing(1))
	flow := bodyFlow("a = " + agentCallText(`outputs = {"verdict": {"type": "object", "additionalProperties": False}}, output_tries = 2, `) + "\n")

	_, err := rig.run(t, flow, againPrompt)

	require.Error(t, err)
	assert.Less(t, len(err.Error()), 3000)
	assert.Contains(t, err.Error(), "(cut)")

	seen := record.all()
	require.Len(t, seen, 2)
	require.NotNil(t, seen[1].request.Lost)
	assert.Less(t, len(seen[1].request.Lost.Continue), 3000)
	assert.Contains(t, seen[1].request.Lost.Continue, "(cut)")

	for _, line := range refusalLines(shown.String()) {
		assert.Less(t, len(line), 3000)
		assert.Contains(t, line, "(cut)")
	}
}

func TestCorrection_ACorrectionThatNamesNoSessionCountsTheCostOfItsSessionOnce(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	silent := costing(1)
	silent.Session = ""
	record := rig.answers([]string{badVerdict, badVerdict, goodVerdict}, costing(1), silent, costing(1))

	_, err := rig.run(t, showVerdict(`outputs = ["verdict"], output_tries = 3, `), againPrompt)
	require.NoError(t, err)

	seen := record.all()
	require.Len(t, seen, 3)
	require.NotNil(t, seen[2].request.Lost)
	assert.Equal(t, "sess-1", seen[2].request.Lost.Session)
	assert.InDelta(t, 2, seen[2].paid, 0, "the session holds the cost of both refused runs")
}

func TestCorrection_TheKeptFileIsANewFileSoALinkToTheOldOneStaysAsItWas(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	record := &starts{}
	other := filepath.Join(t.TempDir(), "other")

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		path := outputPath(request.Prompt)
		if record.take(request) == 1 {
			rig.put(path, badVerdict)
			assert.NoError(t, os.Link(path, other))

			return exited
		}

		rig.put(path, goodVerdict)

		return exited
	}

	_, err := rig.run(t, showVerdict(verdictTwice), againPrompt)

	require.NoError(t, err)
	require.Len(t, record.all(), 2)
	assert.Equal(t, badVerdict, record.all()[1].file)

	raw, err := os.ReadFile(filepath.Clean(other))
	require.NoError(t, err)
	assert.Equal(t, badVerdict, string(raw))
}

func TestCorrection_ARunWithNoSessionStartsFreshWithTheFaultInItsPrompt(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	silent := costing(1)
	silent.Session = ""
	record := rig.answers([]string{badVerdict, goodVerdict}, silent)

	_, err := rig.run(t, showVerdict(verdictTwice), againPrompt)

	require.NoError(t, err)

	seen := record.all()
	require.Len(t, seen, 2)
	assert.Nil(t, seen[1].request.Lost)
	assert.True(t, strings.HasPrefix(seen[1].request.Prompt, seen[0].request.Prompt))
	assert.Contains(t, seen[1].request.Prompt, notAnObject)
}

func TestCorrection_AFileThatStaysWrongFailsWithTheLastReasonAndLogsEachRefusal(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)

	var shown lockedBuffer

	rig.h.opts.Progress = &shown
	rig.answers([]string{badVerdict, `{"other":"x"}`}, exited)

	_, err := rig.run(t, showVerdict(verdictTwice), againPrompt)

	require.ErrorContains(t, err, `did not write the output "verdict"`)

	lines := refusalLines(shown.String())
	require.Len(t, lines, 2)
	assert.Contains(t, lines[0], "step agent:a#1, try 1: beehest refused the output file: ")
	assert.Contains(t, lines[0], notAnObject)
	assert.Contains(t, lines[1], "step agent:a#1, try 2: beehest refused the output file: ")
	assert.Contains(t, lines[1], `did not write the output "verdict"`)
}

func refusalLines(text string) []string {
	var lines []string

	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "refused the output file") {
			lines = append(lines, line)
		}
	}

	return lines
}

func TestCorrection_AFileThatIsNoPlainFileIsRemovedBeforeTheCorrection(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	record := &starts{}

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		path := outputPath(request.Prompt)
		if record.take(request) == 1 {
			assert.NoError(t, os.Remove(path))
			assert.NoError(t, os.Mkdir(path, 0o750))

			return exited
		}

		rig.put(path, goodVerdict)

		return exited
	}

	_, err := rig.run(t, showVerdict(verdictTwice), againPrompt)

	require.NoError(t, err)

	seen := record.all()
	require.Len(t, seen, 2)
	assert.Empty(t, seen[1].file)
	require.NotNil(t, seen[1].request.Lost)
	assert.Contains(t, seen[1].request.Lost.Continue, "is not a regular file")
}

func TestCorrection_AProviderLimitInTheCorrectionKeepsTheFault(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.h.wall = func() time.Time { return limitReset.Add(-30 * time.Millisecond) }
	record := rig.answers([]string{badVerdict, "", goodVerdict}, costing(1), limited(limitReset, 1), costing(1))

	_, err := rig.run(t, showVerdict(verdictTwice), againPrompt)

	require.NoError(t, err)

	seen := record.all()
	require.Len(t, seen, 3)

	lost := seen[2].request.Lost
	require.NotNil(t, lost)
	assert.Equal(t, "sess-limited", lost.Session)

	for _, text := range []string{lost.Continue, lost.Note} {
		assert.Contains(t, text, notAnObject)
		assert.Contains(t, text, "rate limit")
	}

	assert.Equal(t, badVerdict, seen[2].file)
}

func TestCorrection_AMoveToTheFallbackInTheCorrectionStartsFreshWithBothNotes(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	logins := &spentPool{clock: &fallbackClock{}}
	logins.clock.set(fallbackStart)
	rig.h.wall = logins.clock.now
	rig.h.picker = logins
	limit := agent.Result{Outcome: agent.OutcomeLimited, Session: "sess-limited", Limit: &agent.Limit{Kind: agent.LimitRate, ResetsAt: fallbackStart.Add(time.Hour)}}
	record := rig.answers([]string{badVerdict, "", goodVerdict}, exited, limit, exited)

	_, err := rig.run(t, showVerdict(verdictTwice+fallbackArg+`, model = "paid", `), againPrompt)

	require.NoError(t, err)

	seen := record.all()
	require.Len(t, seen, 3)
	assert.Equal(t, "free-model", seen[2].request.Model)
	assert.Nil(t, seen[2].request.Lost, "the other runner does not hold the session")
	assert.Contains(t, seen[2].request.Prompt, notAnObject)
	assert.Contains(t, seen[2].request.Prompt, "rate limit")
}

func TestCorrection_AnEngineKilledInTheCorrectionKeepsTheFault(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ named, session string }{
		"the lost agent named its session": {"sess-2", "sess-2"},
		"the lost agent named none":        {"", "sess-1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			eachStore(t, func(t *testing.T, rig *agentRig) {
				t.Helper()

				record := rig.answers([]string{badVerdict, "", goodVerdict}, costing(1))
				rig.h.agents.hangAt = 2
				rig.h.agents.named = c.named

				ctx, stop := context.WithCancel(t.Context())
				defer stop()

				killed, err := NewEngine(ctx, rig.h.opts, rig.h.deps())
				require.NoError(t, err)
				require.NoError(t, killed.Launch())

				flow := flowFile(t, showVerdict(verdictTwice), againPrompt)
				go func() {
					_, _ = killed.RunFile(testItem, testProject, flow, modeOff()) //nolint:errcheck // the engine stops while the run is open
				}()

				waitOn(t, waiting[struct{}]{what: "the agent of the correction to run", read: func() (struct{}, bool, error) {
					return struct{}{}, len(rig.h.agents.seen()) == 2, nil
				}})
				stop()
				require.NoError(t, killed.Shutdown(t.Context()))

				last := rig.h.engine(t)
				handle, err := dbos.RetrieveWorkflow[ItemResult](last.ctx, testRun)
				require.NoError(t, err)

				_, err = resultOfHandle(t, last.ctx, handle)
				require.NoError(t, err)

				seen := record.all()
				require.Len(t, seen, 3)

				lost := seen[2].request.Lost
				require.NotNil(t, lost)
				assert.Equal(t, c.session, lost.Session)
				assert.Contains(t, lost.Continue, notAnObject)
				assert.Contains(t, lost.Note, notAnObject)
				assert.Equal(t, []string{"show ok"}, rig.h.commands.ran())
			})
		})
	}
}

func TestCorrection_AResumeOfARefusedRunCorrectsItsFile(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	record := rig.answers([]string{badVerdict, goodVerdict}, costing(1))
	engine, client := rig.failedOnce(t, showVerdict(`outputs = ["verdict"], `), againPrompt, notAnObject)

	_, err := resumeAndJoin(t, engine, client)
	require.NoError(t, err)

	seen := record.all()
	require.Len(t, seen, 2)
	require.NotNil(t, seen[1].request.Lost)
	assert.Equal(t, "sess-1", seen[1].request.Lost.Session)
	assert.Contains(t, seen[1].request.Lost.Continue, notAnObject)
	assert.Equal(t, badVerdict, seen[1].file)
}

func TestCorrection_AResumeOnAnotherRunnerStartsFreshWithTheFault(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	record := rig.answers([]string{badVerdict, goodVerdict}, costing(1))
	body := showVerdict(`runner = "oc-go", outputs = ["verdict"], `)
	file := flowFile(t, body, againPrompt)
	engine := rig.h.engine(t)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, notAnObject)

	require.NoError(t, os.WriteFile(file, []byte(strings.ReplaceAll(body, "oc-go", "oc-other")), 0o600))
	require.NoError(t, rig.h.client(t, testVersion).ResumeOnThisFile(testItem))

	handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, testRun)
	require.NoError(t, err)

	_, err = resultOfHandle(t, engine.ctx, handle)
	require.NoError(t, err)

	seen := record.all()
	require.Len(t, seen, 2)
	assert.Equal(t, "oc-other", seen[1].request.Login)
	assert.Nil(t, seen[1].request.Lost, "the other runner does not hold the session")
	assert.Contains(t, seen[1].request.Prompt, notAnObject)
}

func TestCorrection_TheSkillsOfTheResultAreThoseOfEachTry(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	first, second := costing(1), costing(1)
	first.Skills, second.Skills = []string{"tdd", "review"}, []string{"review", "docs"}
	rig.answers([]string{badVerdict, goodVerdict}, first, second)
	flow := bodyFlow("a = " + agentCallText(verdictTwice) + `command(run = ["show", ",".join(a.skills)])` + "\n")

	_, err := rig.run(t, flow, againPrompt)

	require.NoError(t, err)
	assert.Equal(t, []string{"show tdd,review,docs"}, rig.h.commands.ran())
}

func TestCorrection_TheStepLineShowsTheTry(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		bodies []string
		tries  []int
	}{
		"accepted at once": {[]string{goodVerdict}, []int{0}},
		"corrected":        {[]string{badVerdict, goodVerdict}, []int{0, 2}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			rig.answers(c.bodies, exited)

			_, err := rig.run(t, showVerdict(verdictTwice), againPrompt)
			require.NoError(t, err)

			view, err := rig.h.client(t, testVersion).Steps(testRun)
			require.NoError(t, err)
			var tries []int

			for _, line := range view.Steps {
				if line.Name == "agent:a#1" {
					tries = append(tries, line.Try)
				}
			}

			assert.Equal(t, c.tries, tries)
		})
	}
}

func TestRunProgress_NotesNameTheTryOfTheStepThatRuns(t *testing.T) {
	t.Parallel()

	var progress RunProgress

	progress.take(StepLine{Name: "agent:a#1", State: stepRunning, Try: 2}, true)

	assert.Contains(t, progress.Notes(), "now agent:a#1 (try 2)")
}
