package flow

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// checkAgain is the first answer of the small examples to a fix that made no commit.
const checkAgain = "check the commit again"

// redLint is a gate that failed its step lint at the head.
func redLint(head string) GateResult {
	return GateResult{Head: head, Report: "== lint (exit code 2) ==\nTHE-CAUSE\n", Steps: []GateStep{{Name: "lint", Status: failStatus, RC: 2, Output: "THE-CAUSE"}}}
}

// openThenAdopt starts the run on the old text of target, stops the engine while the agent start number hang holds, and puts the new text of target over the open run.
// It returns a function that resumes the run on the new text and waits for its end.
func openThenAdopt(t *testing.T, h *harness, target, before, now string, hang int, start func(*Engine)) func() (ItemResult, error) {
	t.Helper()

	require.NoError(t, os.WriteFile(target, []byte(before), 0o600))

	h.agents.hangAt = hang
	stopCtx, stop := context.WithCancel(t.Context())
	first, err := NewEngine(stopCtx, h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	go start(first)

	waitOn(t, conditionOf(runOfEngine(t, first), func() bool { return len(h.agents.seen()) >= hang }))
	stop()
	require.NoError(t, first.Shutdown(t.Context()))
	expireLease(h)
	require.NoError(t, os.WriteFile(target, []byte(now), 0o600))

	h.agents.hangAt = 0
	require.NoError(t, h.client(t, testVersion).ResumeOnThisFile(testItem))

	engine := h.engine(t)

	return func() (ItemResult, error) {
		return ItemResult{}, acc933Last(t, engine, run.terminal).Status.Error
	}
}

// repositoryText reads a file of the repository, named from the folder of this package.
func repositoryText(t *testing.T, elements ...string) string {
	t.Helper()

	text, err := os.ReadFile(filepath.Join(elements...)) //nolint:gosec // a test reads files of the repository
	require.NoError(t, err)

	return string(text)
}

func TestUnmovedFix_AnOpenRunOfTheOldLoopGoesOnOnTheNewOne(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		hang    int
		answers []string
		pushes  int
		gates   int32
	}{
		"past the push of the fix":    {hang: 4, pushes: 1, gates: 2},
		"in the fix, before its push": {hang: 3, answers: []string{gateAgain}, gates: 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newUnmovedRig(t, unmovedCase{red: 1, fixes: []unmovedFix{{}}})
			own := filepath.Join(filepath.Dir(rig.file), "review_fix.star")
			require.NoError(t, os.WriteFile(rig.file, []byte(strings.Replace(unmovedFlow, "@beehest//review_fix.star", "//review_fix.star", 1)), 0o600))

			resume := openThenAdopt(t, rig.h, own, repositoryText(t, "testdata", "review_fix_before_unmoved.star"), repositoryText(t, "..", "workflow", "lib", "review_fix.star"), tc.hang,
				func(engine *Engine) { _, _ = runPipelineOf(engine, testItem, rig.file) }) //nolint:errcheck // the stop of the engine ends the run, and the test reads the store

			_, questions, err := answerInOrder(t, rig.h, tc.answers, resume)

			require.NoError(t, err)
			assert.Len(t, questions, len(tc.answers))
			assert.Equal(t, tc.gates, rig.gate.runs.Load())

			names, err := rig.h.client(t, testVersion).stepNames(testRun)
			require.NoError(t, err)
			assert.Len(t, namesWith(names, "push:push-fix"), tc.pushes, "%v", names)
			assert.Len(t, namesWith(names, "DBOS.patch-unmoved-fix"), len(tc.answers), "a run that is past the fix records no marker")
		})
	}
}

// smallExample is a run of examples/<name> whose first gate after the implement step is red and whose fix makes no commit.
type smallExample struct {
	*agentRig

	file, before string
}

// smallExamples are the examples with their own loop, with the workflow of each before it asked about a fix with no commit.
func smallExamples() map[string]string {
	return map[string]string{"local": "local_before_unmoved.star", "opencode-local": "opencode_local_before_unmoved.star"}
}

func newSmallExample(t *testing.T, name string) smallExample {
	t.Helper()

	rig := newAgentRig(t)
	folder := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.CopyFS(folder, os.DirFS(filepath.Join("..", "..", "examples", name))))

	rig.h.facts = func(string) model.Project { return model.Project{Name: testProject, BaseBranch: "main"} }
	rig.h.writer = newFakeWriter()
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		if path := verdictPath(request.Prompt); path != "" {
			rig.put(path, `{"verdict":"approve"}`)
		}

		return costing(1)
	}

	passed := GateResult{Passed: true, Head: rig.head}
	rig.h.gate.results = []GateResult{redLint(rig.head), passed}

	// The local example gates the repository before the first agent too.
	if name == "local" {
		rig.h.gate.results = append([]GateResult{passed}, rig.h.gate.results...)
	}

	return smallExample{agentRig: rig, file: filepath.Join(folder, "workflow.star"), before: repositoryText(t, "testdata", smallExamples()[name])}
}

// fixPrompts are the prompts of the fix calls of a small example, in order.
func (s smallExample) fixPrompts() []string {
	prompts := []string{}

	for _, request := range s.h.agents.seen() {
		if strings.HasPrefix(request.Prompt, "Fix each problem") {
			prompts = append(prompts, request.Prompt)
		}
	}

	return prompts
}

func (s smallExample) start(engine *Engine) (ItemResult, error) {
	return engine.RunFile(testItem, testProject, s.file, modeOff())
}

func TestUnmovedFix_ASmallExampleAsksBeforeItChecksTheSameCommitAgain(t *testing.T) {
	t.Parallel()

	for example := range smallExamples() {
		for name, tc := range map[string]struct {
			answers []string
			refusal string
			checks  int
			fixes   int
		}{
			"stop":        {answers: []string{stopTheRun}, refusal: "the owner stopped the run", checks: 1, fixes: 1},
			"check again": {answers: []string{checkAgain}, checks: 2, fixes: 1},
			"three answers": {
				answers: []string{tellAgent, "one", tellAgent, "two", tellAgent, "three", tellAgent, "four"},
				refusal: "made no commit for item", checks: 1, fixes: 4,
			},
		} {
			t.Run(example+" "+name, func(t *testing.T) {
				t.Parallel()

				s := newSmallExample(t, example)
				engine := s.h.engine(t)

				_, questions, err := answerInOrder(t, s.h, tc.answers, func() (ItemResult, error) { return s.start(engine) })

				if tc.refusal == "" {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, tc.refusal)
				}

				require.NotEmpty(t, questions)
				assert.Contains(t, questions[0], "lint (exit code 2)")
				assert.Len(t, namesWith(stepNamesOf(t, engine, testRun), "gate:check"), tc.checks)

				prompts := s.fixPrompts()
				require.Len(t, prompts, tc.fixes)
				assert.Contains(t, prompts[len(prompts)-1], "THE-CAUSE", "each fix gets the lines of the failed step")
			})
		}
	}
}

func TestUnmovedFix_AnOpenRunOfAnOldSmallExampleGoesOnOnTheNewOne(t *testing.T) {
	t.Parallel()

	for example := range smallExamples() {
		for name, tc := range map[string]struct {
			hang    int
			answers []string
		}{
			"past the check after the fix": {hang: 4},
			"in the fix":                   {hang: 3, answers: []string{checkAgain}},
		} {
			t.Run(example+" "+name, func(t *testing.T) {
				t.Parallel()

				s := newSmallExample(t, example)
				resume := openThenAdopt(t, s.h, s.file, s.before, repositoryText(t, "..", "..", "examples", example, "workflow.star"), tc.hang,
					func(engine *Engine) { _, _ = s.start(engine) }) //nolint:errcheck // the stop of the engine ends the run, and the test reads the store

				_, questions, err := answerInOrder(t, s.h, tc.answers, resume)

				require.NoError(t, err)
				assert.Len(t, questions, len(tc.answers))

				names, err := s.h.client(t, testVersion).stepNames(testRun)
				require.NoError(t, err)
				assert.Len(t, namesWith(names, "gate:check"), 2, "%v", names)
			})
		}
	}
}
