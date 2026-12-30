package flow

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// answeredTitle is the title that a lane writes after the answer to its question.
const answeredTitle = "Drop old entries after a day"

// holdingShort is a rig whose lane of the kind writes the note and leaves out the named outputs. The step that the answer resumes writes every output, with answeredTitle.
func holdingShort(t *testing.T, kind, note string, left []string) (*committingRig, *fakeWriter, string) {
	t.Helper()

	rig, writer, file := holdingRigAnswered(t, kind, note, changesThrough(1), designReviewLimit, "[]", false)
	laneWords(rig.agentRig, func(of string) (string, string) {
		if of == "answer" {
			return answeredTitle, "The cache drops an entry after a day."
		}

		return "a title", "a body"
	})
	keepsTheDraft(rig.agentRig)
	rewrites(rig.agentRig, func(request AgentRequest) bool { return holdsInRequest(kind, request, false) }, func(outputs map[string]string) {
		outputs["hold"] = note
		for _, name := range left {
			delete(outputs, name)
		}
	})

	return rig, writer, file
}

// rewrites changes the output file of each request that match accepts: change gets the clean outputs that the request declares.
func rewrites(rig *agentRig, match func(AgentRequest) bool, change func(outputs map[string]string)) {
	inner := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := inner(request)

		if match(request) {
			outputs := holdOutputs(laneKind(request), "", "[]", request.Outputs)
			change(outputs)
			rig.putOutputs(request.OutputFile, outputs)
		}

		return result
	}
}

func TestExampleHold_ALaneThatAsksMayLeaveOutEveryOtherOutput(t *testing.T) {
	t.Parallel()

	implement := []string{"report", "uncaused", "pr_title", "pr_text"}
	fix := append(slices.Clone(implement), "resolved", "wontfix")

	for kind, others := range map[string][]string{"implement": implement, "fix": fix} {
		cases := [][]string{others}
		for _, name := range others {
			cases = append(cases, []string{name})
		}

		for _, left := range cases {
			t.Run(kind+" without "+strings.Join(left, " "), func(t *testing.T) {
				t.Parallel()

				rig, writer, file := holdingShort(t, kind, holdNote, left)
				engine := rig.h.engine(t)

				result, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(engine, file) })

				require.NoError(t, err, "the owner answered the question, so the run goes on")
				assert.NotEqual(t, "needs-user", childOf(t, result).Reason)
				assert.Equal(t, []string{testProject + "|" + testItem + "|hold", testProject + "|" + testItem + "|open"}, writer.statuses)
				assert.Contains(t, writer.notes[0], holdText, "the question reaches the owner")
				require.Len(t, requestsWith(rig.agentRig, answerMarker), 1)

				public := strings.Join(slices.Concat(rig.h.forge.opened, rig.h.forge.editWrites), "\n")
				assert.Contains(t, public, answeredTitle, "the pull request has the title of the resumed step")
			})
		}
	}
}

func TestExampleHold_ALaneThatAsksNothingMustWriteTheTitle(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"implement", "fix"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			rig, writer, file := holdingShort(t, kind, "", []string{"pr_title"})

			_, err := runPipeline(rig.h.engine(t), file)

			require.ErrorContains(t, err, `the agent did not write the output "pr_title"`)
			assert.Empty(t, writer.statuses, "no question, so no hold")
		})
	}
}

func TestExampleHold_AnAnsweredLaneThatAsksNothingMustWriteTheTitle(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"implement", "fix"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			rig, _, file := holdingShort(t, kind, holdNote, []string{"pr_title", "pr_text"})
			rewrites(rig.agentRig, func(request AgentRequest) bool { return strings.Contains(request.Prompt, answerMarker) }, func(outputs map[string]string) { delete(outputs, "pr_title") })

			engine := rig.h.engine(t)

			_, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(engine, file) })

			require.ErrorContains(t, err, `the agent did not write the output "pr_title"`)
		})
	}
}

func TestExampleHold_AnAnsweredLaneMayAskAgainWithTheNoteAlone(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"implement", "fix"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			rig, writer, file := holdingShort(t, kind, holdNote, []string{"report", "uncaused", "pr_title", "pr_text", "resolved", "wontfix"})

			var answers atomic.Int32

			rewrites(rig.agentRig, func(request AgentRequest) bool {
				return strings.Contains(request.Prompt, answerMarker) && answers.Add(1) == 1
			}, func(outputs map[string]string) {
				clear(outputs)
				outputs["hold"] = holdNote
			})

			engine := rig.h.engine(t)

			_, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(engine, file) })

			require.NoError(t, err)
			assert.Len(t, requestsWith(rig.agentRig, answerMarker), 2, "each question got an answer")
			assert.Len(t, writer.notes, 2)
		})
	}
}

func TestExampleHold_ABadNoteWithNoOtherOutputFailsWithTheFieldNamed(t *testing.T) {
	t.Parallel()

	for note, want := range map[string]string{
		`{"options":["a","b"],"recommendation":"a"}`:                "the hold note has no question",
		`{"question":"q","options":["a"],"recommendation":"a"}`:     "the hold note has fewer than two options",
		`{"question":"q","options":["a","b"]}`:                      "the hold note has no recommendation",
		`{"question":"q","options":["a","b"],"recommendation":" "}`: "the hold note has no recommendation",
		"Should I go on?": "the hold note is not a JSON object",
	} {
		t.Run(note, func(t *testing.T) {
			t.Parallel()

			rig, writer, file := holdingShort(t, "implement", note, []string{"report", "uncaused", "pr_title", "pr_text"})

			_, err := runPipeline(rig.h.engine(t), file)

			require.ErrorContains(t, err, want)
			assert.Empty(t, writer.notes)
			assert.Empty(t, writer.statuses)
		})
	}
}

// oldHoldFile puts the workflow file with no sole output in place and returns the text of the new file.
func oldHoldFile(t *testing.T, file string) []byte {
	t.Helper()

	now, err := os.ReadFile(file) //nolint:gosec // the file lies in the temp folder of this test
	require.NoError(t, err)

	old := strings.NewReplacer("        sole_output = HOLD_OUTPUT,\n", "", "sole_output = HOLD_OUTPUT, ", "").Replace(string(now))
	require.Equal(t, 6, strings.Count(string(now), "sole_output = HOLD_OUTPUT"), "the plan step, the implement step, the fix step and the three steps that an answer resumes")
	require.NotContains(t, old, "sole_output")
	require.NoError(t, os.WriteFile(file, []byte(old), 0o600)) //nolint:gosec // the file lies in the temp folder of this test

	return now
}

func TestExampleHold_ARunThatWasOpenOnTheOldFileGoesOnOnTheNewFile(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		kind string
		// hang is the number of the agent start that hangs while the file changes. Zero stops the run in the wait for the owner.
		hang int
		left []string
	}{
		"stopped in the implement step that asks": {"implement", 2, []string{"report", "uncaused", "pr_title", "pr_text"}},
		"stopped in the wait for the owner":       {"implement", 0, nil},
		"stopped in the fix step that asks":       {"fix", 5, []string{"report", "uncaused", "pr_title", "pr_text", "resolved", "wontfix"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, writer, file := holdingShort(t, tc.kind, holdNote, tc.left)
			now := oldHoldFile(t, file)
			h := rig.h
			h.agents.hangAt = tc.hang

			stopCtx, stop := context.WithCancel(t.Context())
			first, err := NewEngine(stopCtx, h.opts, h.deps())
			require.NoError(t, err)
			require.NoError(t, first.Launch())

			done := pipelineInBackground(first, file)

			waitOn(t, conditionOf(runOfEngine(t, first), func() bool {
				if tc.hang == 0 {
					writer.mu.Lock()
					defer writer.mu.Unlock()

					return len(writer.statuses) > 0
				}

				return len(h.agents.seen()) >= tc.hang
			}))

			if tc.hang > 0 {
				assert.Contains(t, h.agents.seen()[tc.hang-1].Prompt, map[string]string{"implement": implementMarker, "fix": fixMarker}[tc.kind], "the run stops in the step under test")
			}

			stop()
			require.NoError(t, first.Shutdown(t.Context()))
			receive(t, done)
			expireLease(h)

			require.NoError(t, os.WriteFile(file, now, 0o600))

			h.agents.hangAt = 0
			client := h.client(t, testVersion)
			require.NoError(t, client.ResumeOnThisFile(testItem))

			engine := h.engine(t)

			waitOn(t, conditionOf(runOfEngine(t, engine), func() bool { return client.Reply(testItem, Reply{Text: holdAnswer}) == nil }))

			last := acc933Last(t, engine, run.terminal)
			require.Equal(t, runDone, stateOf(last.Status.Status), "the run ends done: %v", last.Status.Error)
			assert.Len(t, requestsWith(rig.agentRig, answerMarker), 1, "the answer resumed the lane")
		})
	}
}
