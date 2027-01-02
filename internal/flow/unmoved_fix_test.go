package flow

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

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
	// quiet is a red gate that names no failed step.
	quiet bool
}

func (g *redHeadGate) Run(ctx context.Context, project, item, base string, job GateJob) (GateResult, error) {
	result, err := g.headGate.Run(ctx, project, item, base, job)
	if err != nil || g.runs.Load() > g.red {
		return result, err
	}

	result.Passed, result.Report = false, "== lint (exit code 2) ==\nTHE-CAUSE\n"
	result.Steps = []GateStep{{Name: "lint", Status: failStatus, RC: 2, Output: "THE-CAUSE"}}

	if g.quiet {
		result.Steps = []GateStep{{Name: "lint", Status: passStatus}}
	}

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
// findingsIn lists the reviews that give the findings, and none is the first one. args replace the rounds of the loop.
type unmovedCase struct {
	red        int32
	quiet      bool
	findings   string
	findingsIn []int
	args       string
	fixes      []unmovedFix
	answers    []string
}

// unmovedFix is what one fix agent does. longReport puts more text in front of the report than a question shows. badReport writes a report that the check of the lane in laneFirst refuses, and breaksRule is a run with a violation.
type unmovedFix struct {
	commits, leaves, removes, badReport, longReport, breaksRule bool
	resolved, wontfix                                           string
}

// laneFirst puts a check of the report of the lane before the gate, as the remediation example does.
const laneFirst = `, rounds = 4, lane_check_first = True, gate_when_ready = True, lane_check = lambda lane: "WRONG-REPORT" if getattr(lane, "report", "") == "BAD" else ""`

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
	gate := &redHeadGate{headGate: &headGate{t: t, dir: rig.dir}, red: c.red, quiet: c.quiet}
	writer := newFakeWriter()
	rig.h.gate.via, rig.h.writer = gate, writer
	rig.h.facts = func(string) model.Project { return model.Project{Source: rig.dir} }
	rig.h.commands.reply = gitReply(t, rig.dir)

	run := &unmovedRun{writer: writer}
	rig.h.agents.result = unmovedAgents(t, rig, c, run)

	file := writeFlow(t, strings.Replace(unmovedFlow, ", rounds = 3", cmp.Or(c.args, ", rounds = 3"), 1))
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

		if strings.HasPrefix(request.Prompt, "FIX") {
			run.prompts = append(run.prompts, request.Prompt)
			n := len(run.prompts)

			return c.fixes[min(n, len(c.fixes))-1].work(t, rig, request.OutputFile, n)
		}

		result := exited

		if strings.HasPrefix(request.Prompt, "REVIEW") {
			run.reviews = append(run.reviews, request.Prompt)
			n := len(run.reviews)
			asks := slices.Contains(c.findingsIn, n) || c.findingsIn == nil && n == 1
			rig.putOutputs(outputPath(request.Prompt), oneReview(asks, c.findings))
			result.Text = "TEXT-OF-THE-REVIEW"
		}

		return result
	}
}

// work does what the fix agent with the number n does, and returns how it ended.
func (f unmovedFix) work(t *testing.T, rig *agentRig, output string, n int) agent.Result {
	t.Helper()

	result := exited

	if f.commits {
		gitIn(t, rig.dir, "commit", "-q", "--allow-empty", "-m", "a fix")
	}

	if f.leaves {
		leaveStray(t, rig.dir)
	}

	if f.removes {
		tidyStray(t, rig.dir)
	}

	if f.breaksRule {
		result.Violations = []string{"A-BROKEN-RULE"}
	}

	// The number tells the question about one fix from the question about the next one.
	report := fmt.Sprintf("REPORT-OF-THE-AGENT %d", n)
	if f.badReport {
		report = "BAD"
	}

	if f.longReport {
		report = "START-OF-THE-REPORT" + strings.Repeat("x", 2000) + report
	}

	rig.putOutputs(output, map[string]string{"report": report, "resolved": orEmptyList(f.resolved), "wontfix": orEmptyList(f.wontfix)})

	return result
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

// oneReview is the output of a review: the one that asks gives the findings when there are any, and each other one approves.
func oneReview(asks bool, findings string) map[string]string {
	if asks && findings != "" {
		return map[string]string{"verdict": "changes", "findings": findings}
	}

	return map[string]string{"verdict": "approve", "findings": "[]"}
}

// answerInOrder runs the item and gives each answer to the next question of the run. It returns the texts of the questions.
func answerInOrder(t *testing.T, h *harness, answers []string, run func() (ItemResult, error)) (ItemResult, []string, error) {
	t.Helper()

	// turn is what the run does next: it asks a question that takes the next answer, or it ends.
	type turn struct {
		asked string
		ended *runOutcome
	}

	client := h.client(t, testVersion)
	done := make(chan turn, 1)
	questions := []string{}

	go func() {
		result, err := run()
		done <- turn{ended: &runOutcome{result: result, err: err}}
	}()

	next := waiting[turn]{
		what: "the run to end or to ask", run: runOfClient(t, client), ch: done,
		last: func() string { return fmt.Sprintf("questions so far: %q", questions) },
		read: func() (turn, bool, error) {
			question := openQuestion(t, client)
			if question == "" || len(questions) == len(answers) || len(questions) > 0 && question == questions[len(questions)-1] {
				return turn{}, false, nil
			}

			return turn{asked: question}, client.Reply(testItem, Reply{Text: answers[len(questions)]}) == nil, nil
		},
	}

	for {
		got := waitOn(t, next)
		if got.ended != nil {
			return got.ended.result, questions, got.ended.err
		}

		questions = append(questions, got.asked)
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

func TestUnmovedFix_AWrongReportAfterTheOwnerAskedForTheGateGetsNoSecondQuestion(t *testing.T) {
	t.Parallel()

	run := runUnmoved(t, unmovedCase{red: 1, args: laneFirst, fixes: []unmovedFix{{badReport: true}, {}}, answers: []string{gateAgain, stopTheRun}})

	require.NoError(t, run.err)
	assert.True(t, run.value.Approved)
	assert.Len(t, run.questions, 1, "the answer holds until the gate runs")
	assert.EqualValues(t, 2, run.gates)
	require.Len(t, run.prompts, 2)
	assert.Contains(t, run.prompts[1], "WRONG-REPORT")
}

func TestUnmovedFix_AGateThatIsRedAgainAsksAgain(t *testing.T) {
	t.Parallel()

	run := runUnmoved(t, unmovedCase{red: 2, args: laneFirst, fixes: []unmovedFix{{}}, answers: []string{gateAgain, stopTheRun}})

	require.NoError(t, run.err)
	assert.True(t, run.value.Stopped)
	assert.Len(t, run.questions, 2, "the answer was for one gate")
	assert.EqualValues(t, 2, run.gates)
}

func TestUnmovedFix_TheOpenFindingsStayWithARedGateAndAWrongReport(t *testing.T) {
	t.Parallel()

	run := runUnmoved(t, unmovedCase{
		red: 2, args: laneFirst, findings: oneFinding, findingsIn: []int{1, 2, 3}, answers: []string{gateAgain, stopTheRun},
		fixes: []unmovedFix{{commits: true}, {commits: true}, {badReport: true}, {}, {commits: true}},
	})

	require.NoError(t, run.err)
	assert.Len(t, run.questions, 1)
	require.Len(t, run.prompts, 5)

	for i, cause := range map[int]string{2: "THE-CAUSE", 3: "WRONG-REPORT", 4: "THE-CAUSE"} {
		assert.Contains(t, run.prompts[i], cause)
		assert.Contains(t, run.prompts[i], "TEXT-OF-THE-REVIEW", "the finding that the last scoped review left open, in fix %d", i+1)
	}
}

func TestUnmovedFix_AFixThatBrokeARuleGoesToTheNextReviewWithNoQuestion(t *testing.T) {
	t.Parallel()

	run := runUnmoved(t, unmovedCase{findings: oneFinding, fixes: []unmovedFix{{breaksRule: true}, {commits: true}}, answers: []string{stopTheRun}})

	require.NoError(t, run.err)
	assert.Empty(t, run.questions)
	assert.True(t, run.value.Approved)
	require.Len(t, run.prompts, 2)
	assert.Contains(t, run.prompts[1], "A-BROKEN-RULE")
}

func TestUnmovedFix_ABrokenRuleStaysOpenAfterTheAnswerOfTheOwner(t *testing.T) {
	t.Parallel()

	run := runUnmoved(t, unmovedCase{red: 1, fixes: []unmovedFix{{breaksRule: true}, {commits: true}}, answers: []string{tellAgent, "THE-ANSWER"}})

	require.NoError(t, run.err)
	require.Len(t, run.prompts, 3)
	assert.Contains(t, run.prompts[2], "A-BROKEN-RULE", "the review approves the next fix, and the rule that the fix before it broke still sends it back")
}

func TestUnmovedFix_AFixAfterALeftFileStillGetsTheReportOfTheRedGate(t *testing.T) {
	t.Parallel()

	run := runUnmoved(t, unmovedCase{red: 1, fixes: []unmovedFix{{leaves: true}, {removes: true}, {commits: true}}, answers: []string{tellAgent, "THE-ANSWER"}})

	require.NoError(t, run.err)
	require.Len(t, run.prompts, 3)
	assert.Contains(t, run.prompts[1], strayFile)
	assert.Contains(t, run.prompts[1], "THE-CAUSE")
	assert.Contains(t, run.prompts[2], "THE-ANSWER")
	assert.Contains(t, run.prompts[2], "THE-CAUSE")
}

func TestUnmovedFix_TheQuestionSaysThatTheGateFailedOnlyForAGateThatFailedAtThisCommit(t *testing.T) {
	t.Parallel()

	quiet := runUnmoved(t, unmovedCase{red: 1, quiet: true, fixes: []unmovedFix{{}}, answers: []string{stopTheRun}})
	require.NoError(t, quiet.err)
	require.Len(t, quiet.questions, 1)
	assert.Contains(t, quiet.questions[0], "The gate failed at this commit and named no failed step.")

	moved := runUnmoved(t, unmovedCase{red: 1, findings: oneFinding, findingsIn: []int{2}, fixes: []unmovedFix{{commits: true}, {}}, answers: []string{stopTheRun}})
	require.NoError(t, moved.err)
	require.Len(t, moved.questions, 1)
	assert.NotContains(t, moved.questions[0], "The gate failed", "the red gate read the commit before the fix")
	assert.Contains(t, moved.questions[0], "review the commit again")
	assert.NotContains(t, moved.questions[0], gateAgain)
}

func TestUnmovedFix_AClaimAtACommitAfterTheRedGateGetsNoQuestion(t *testing.T) {
	t.Parallel()

	run := runUnmoved(t, unmovedCase{red: 1, findings: oneFinding, findingsIn: []int{2}, fixes: []unmovedFix{{commits: true}, {resolved: `["f-1"]`}}, answers: []string{stopTheRun}})

	require.NoError(t, run.err)
	assert.Empty(t, run.questions, "the review judges the claim, and the red gate read another commit")
	assert.True(t, run.value.Approved)
}

func TestUnmovedFix_TheQuestionShowsTheEndOfALongReport(t *testing.T) {
	t.Parallel()

	run := runUnmoved(t, unmovedCase{red: 1, fixes: []unmovedFix{{longReport: true}}, answers: []string{stopTheRun}})

	require.NoError(t, run.err)
	require.Len(t, run.questions, 1)
	assert.Contains(t, run.questions[0], "REPORT-OF-THE-AGENT")
	assert.NotContains(t, run.questions[0], "START-OF-THE-REPORT")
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
	statuses := holdStatuses(run.writer)
	require.NotEmpty(t, statuses)
	assert.Contains(t, statuses[len(statuses)-1], "open", "the answer for the agent takes the item off hold")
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
	assert.Equal(t, []string{"DBOS.patch-" + baseFetchPatch}, namesWith(run.names, "DBOS.patch-"), "the loop marks only its fetch of the base: a run whose fixes all commit records no step of the question")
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
