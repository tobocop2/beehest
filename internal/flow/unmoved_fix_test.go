package flow

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// The answers of the question about a fix that made no commit.
const (
	gateAgain   = "run the gate again"
	reviewAgain = "review the commit again"
	tellAgent   = "answer the agent"
	stopTheRun  = "stop the run"
)

// redHeadGate is a headGate that fails its step lint on the first runs of the gate: red counts them.
type redHeadGate struct {
	*headGate

	red int32
}

func (g *redHeadGate) Run(ctx context.Context, project, item, base string, job GateJob) (GateResult, error) {
	result, err := g.headGate.Run(ctx, project, item, base, job)
	if err != nil || g.runs.Load() > g.red {
		return result, err
	}

	result.Passed, result.Report = false, "== lint (exit code 2) ==\nTHE-CAUSE\n"
	result.Steps = []GateStep{{Name: "lint", Status: failStatus, RC: 2, Output: "THE-CAUSE"}}

	return result, nil
}

// unmovedFlow is the review loop with the pushes of the fixes on the branch of the item.
const unmovedFlow = "load(\"@beehest//review_fix.star\", \"review_fix\")\n\n" +
	"def main(item):\n" +
	"    return pipeline(item)\n\n" +
	"def pipeline(item):\n" +
	"    impl = agent(name = \"implement\", prompt = \"prompts/impl.md\", model = \"sonnet\")\n" +
	"    loop = review_fix(item, impl, \"prompts/review.md\", \"prompts/fix.md\", base = \"main\", rounds = 3, fix_outputs = [\"report\"], push_branch = item.id, steps = " + loopSteps + ")\n" +
	"    return {\"approved\": loop.review != None and loop.review.verdict == \"approve\", \"stopped\": loop.stopped, \"fixes\": len(loop.lanes)}\n"

// unmovedCase is one run of the loop: the first runs of the gate that are red, the findings of the first scoped review, the outputs of each fix with whether it commits, and the answers in order.
type unmovedCase struct {
	red      int32
	findings string
	fixes    []unmovedFix
	answers  []string
}

type unmovedFix struct {
	commits           bool
	resolved, wontfix string
}

// unmovedRun is what the run did: its value, the prompts of the fixes, the count of the reviews and of the gates, the questions that a person read, and the step names.
type unmovedRun struct {
	value struct {
		Approved bool `json:"approved"`
		Stopped  bool `json:"stopped"`
		Fixes    int  `json:"fixes"`
	}
	err       error
	prompts   []string
	reviews   []string
	gates     int32
	questions []string
	writer    *fakeWriter
	names     []string
}

// unmovedRig is the loop of a case before it runs: the harness, the gate, the workflow file and what the run did so far.
type unmovedRig struct {
	*agentRig

	gate *redHeadGate
	file string
	run  *unmovedRun
}

// newUnmovedRig puts the case over a real repository, so a fix that makes no commit leaves the real head where it was.
func newUnmovedRig(t *testing.T, c unmovedCase) unmovedRig {
	t.Helper()

	rig := workRig(t, "src/a.go")
	gate := &redHeadGate{headGate: &headGate{t: t, dir: rig.dir}, red: c.red}
	writer := newFakeWriter()
	rig.h.gate.via, rig.h.writer = gate, writer
	rig.h.facts = func(string) model.Project { return model.Project{Source: rig.dir} }
	rig.h.commands.reply = gitReply(t, rig.dir)

	run := &unmovedRun{writer: writer}
	rig.h.agents.result = unmovedAgents(t, rig, c, run)

	file := writeFlow(t, unmovedFlow)
	require.NoError(t, os.MkdirAll(filepath.Join(filepath.Dir(file), "prompts"), 0o750))

	for name, body := range map[string]string{"impl": "IMPL\n", "review": "REVIEW\nWrite to {{ .output_file }}\nsince {{ .since }}\n", "fix": "FIX\n{{ .findings }}\n"} {
		require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), "prompts", name+".md"), []byte(body), 0o600))
	}

	return unmovedRig{agentRig: rig, gate: gate, file: file, run: run}
}

// unmovedAgents are the agents of the case. They record each prompt of a fix and of a review in run.
func unmovedAgents(t *testing.T, rig *agentRig, c unmovedCase, run *unmovedRun) func(AgentRequest) agent.Result {
	t.Helper()

	var mu sync.Mutex

	return func(request AgentRequest) agent.Result {
		mu.Lock()
		defer mu.Unlock()

		switch {
		case strings.HasPrefix(request.Prompt, "FIX"):
			fix := c.fixes[min(len(run.prompts), len(c.fixes)-1)]
			run.prompts = append(run.prompts, request.Prompt)

			if fix.commits {
				gitIn(t, rig.dir, "commit", "-q", "--allow-empty", "-m", "a fix")
			}

			rig.putOutputs(request.OutputFile, map[string]string{"report": "REPORT-OF-THE-AGENT", "resolved": orEmptyList(fix.resolved), "wontfix": orEmptyList(fix.wontfix)})
		case strings.HasPrefix(request.Prompt, "REVIEW"):
			run.reviews = append(run.reviews, request.Prompt)
			rig.putOutputs(outputPath(request.Prompt), firstReview(len(run.reviews), c.findings))
		}

		return exited
	}
}

// runUnmoved runs the loop of the case to its end and gives the answers in order.
func runUnmoved(t *testing.T, c unmovedCase) unmovedRun {
	t.Helper()

	rig := newUnmovedRig(t, c)
	engine := rig.h.engine(t)
	result, questions, err := answerInOrder(t, rig.h, c.answers, func() (ItemResult, error) { return runPipelineOf(engine, testItem, rig.file) })
	run := *rig.run
	run.err, run.questions, run.gates, run.names = err, questions, rig.gate.runs.Load(), stepNamesOf(t, engine, testRun)

	if err == nil {
		require.NoError(t, json.Unmarshal(result.Value, &run.value))
	}

	return run
}

func orEmptyList(text string) string {
	if text == "" {
		return "[]"
	}

	return text
}

// firstReview is the output of review n: the first one asks for changes when there are findings, and each later one approves.
func firstReview(n int, findings string) map[string]string {
	if n == 1 && findings != "" {
		return map[string]string{"verdict": "changes", "findings": findings}
	}

	return map[string]string{"verdict": "approve", "findings": "[]"}
}

// answerInOrder runs the item and gives each answer to the next question of the run. It returns the texts of the questions.
func answerInOrder(t *testing.T, h *harness, answers []string, run func() (ItemResult, error)) (ItemResult, []string, error) {
	t.Helper()

	client := h.client(t, testVersion)
	done := make(chan runOutcome, 1)
	questions := []string{}
	deadline := time.Now().Add(eventTimeout)

	go func() {
		result, err := run()
		done <- runOutcome{result: result, err: err}
	}()

	for {
		select {
		case outcome := <-done:
			return outcome.result, questions, outcome.err
		default:
		}

		if question := openQuestion(t, client); question != "" && len(questions) < len(answers) && (len(questions) == 0 || question != questions[len(questions)-1]) {
			if client.Reply(testItem, Reply{Text: answers[len(questions)]}) == nil {
				questions = append(questions, question)
			}
		}

		require.False(t, time.Now().After(deadline), "the run neither ended nor asked. Questions so far: %q", questions)
		time.Sleep(20 * time.Millisecond)
	}
}

const oneFinding = `[{"id":"","severity":"high","path":"src/a.go","text":"a fault"}]`

func TestUnmovedFix_ARedGateAndNoCommitAskTheOwnerAndStartNoPushReviewOrGate(t *testing.T) {
	t.Parallel()

	run := runUnmoved(t, unmovedCase{red: 1, fixes: []unmovedFix{{}}, answers: []string{stopTheRun}})

	require.NoError(t, run.err)
	assert.True(t, run.value.Stopped)
	assert.EqualValues(t, 1, run.gates, "no second gate at the commit")
	assert.Len(t, run.reviews, 1, "only the review of the implementer")
	assert.Empty(t, namesWith(run.names, "push:push-fix"))
	require.Len(t, run.questions, 1)
	assert.Contains(t, run.questions[0], "lint (exit code 2)")
	assert.Contains(t, run.questions[0], "REPORT-OF-THE-AGENT")
	statuses := holdStatuses(run.writer)
	require.NotEmpty(t, statuses)
	assert.Contains(t, statuses[len(statuses)-1], "hold", "a stopped item stays on hold")
	assert.NotContains(t, strings.Join(holdNotes(run.writer), "\n"), "REPORT-OF-THE-AGENT", "the tracker gets no text of the agent")
}

func TestUnmovedFix_TheOwnerRunsTheGateAgainAtTheSameCommit(t *testing.T) {
	t.Parallel()

	run := runUnmoved(t, unmovedCase{red: 1, fixes: []unmovedFix{{}}, answers: []string{gateAgain}})

	require.NoError(t, run.err)
	assert.True(t, run.value.Approved)
	assert.EqualValues(t, 2, run.gates)
	assert.Len(t, run.reviews, 2, "the review of the implementer and the full review, and no scoped review of an empty diff")
	assert.Len(t, run.prompts, 1)
}

func TestUnmovedFix_TheAnswerOfTheOwnerReachesTheNextFixInFrontOfTheReport(t *testing.T) {
	t.Parallel()

	run := runUnmoved(t, unmovedCase{red: 1, fixes: []unmovedFix{{}, {commits: true}}, answers: []string{tellAgent, "THE-ANSWER"}})

	require.NoError(t, run.err)
	assert.True(t, run.value.Approved)
	require.Len(t, run.prompts, 2)
	assert.Contains(t, run.prompts[1], "THE-ANSWER")
	assert.Contains(t, run.prompts[1], "THE-CAUSE", "the next fix still gets the lines of the failed step")
	assert.Len(t, namesWith(run.names, "push:push-fix"), 1, "the fix with a commit is pushed")
}

func TestUnmovedFix_AfterThreeAnswersTheRunRefuses(t *testing.T) {
	t.Parallel()

	run := runUnmoved(t, unmovedCase{red: 9, fixes: []unmovedFix{{}}, answers: []string{tellAgent, "one", tellAgent, "two", tellAgent, "three", tellAgent, "four"}})

	require.ErrorContains(t, run.err, "REFUSE: the fix agent made no commit, also after 3 answers")
	assert.EqualValues(t, 1, run.gates)
}

func TestUnmovedFix_AFixWithACommitGoesOnWithNoQuestion(t *testing.T) {
	t.Parallel()

	run := runUnmoved(t, unmovedCase{red: 1, fixes: []unmovedFix{{commits: true}}})

	require.NoError(t, run.err)
	assert.True(t, run.value.Approved)
	assert.EqualValues(t, 2, run.gates)
	assert.Len(t, run.reviews, 3)
	assert.Len(t, namesWith(run.names, "push:push-fix"), 1)
	assert.Empty(t, namesWith(run.names, "DBOS.patch-"), "a run whose fixes all commit records no new step")
}

func TestUnmovedFix_AFindingThatTheFixLeavesWithNoWordAsksTheOwner(t *testing.T) {
	t.Parallel()

	run := runUnmoved(t, unmovedCase{findings: oneFinding, fixes: []unmovedFix{{}}, answers: []string{reviewAgain}})

	require.NoError(t, run.err)
	require.Len(t, run.questions, 1)
	require.Len(t, run.reviews, 3)
	assert.Contains(t, run.reviews[1], "since origin/main", "the review reads the whole change and not an empty diff")
	assert.Empty(t, namesWith(run.names, "push:push-fix"))
}

func TestUnmovedFix_AClaimAboutAFindingGoesToTheNextReviewWithNoQuestionAndNoPush(t *testing.T) {
	t.Parallel()

	for name, fix := range map[string]unmovedFix{"wontfix": {wontfix: `[{"id":"f-1","reason":"by design"}]`}, "resolved": {resolved: `["f-1"]`}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := runUnmoved(t, unmovedCase{findings: oneFinding, fixes: []unmovedFix{fix}})

			require.NoError(t, run.err)
			assert.True(t, run.value.Approved)
			assert.Len(t, run.reviews, 3)
			assert.Empty(t, namesWith(run.names, "push:push-fix"))
		})
	}
}

// namesWith lists the step names that start with the prefix.
func namesWith(names []string, prefix string) []string {
	found := []string{}

	for _, name := range names {
		if strings.HasPrefix(name, prefix) {
			found = append(found, name)
		}
	}

	return found
}
