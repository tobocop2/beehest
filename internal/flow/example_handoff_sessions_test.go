package flow

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// sessionWindow is the window of the stand-in sessions in thousands of tokens, the default window of the engine.
const sessionWindow = 200

// fourFixReviews is the number of reviews with the verdict changes that give four fixes: three scoped reviews and a full review of the first candidate, then the scoped review of the second.
const fourFixReviews = 5

// fixStep matches each fix call and each replacement of a fix.
var fixStep = regexp.MustCompile(`^agent:fix-scoped-[0-9]+(-[0-9]+)?$`)

// growingSessions is a stand-in agent whose sessions have a size. Each call adds the size that grow gives to its session, and a call that reaches its share of the window stops at the context cap.
type growingSessions struct {
	mu    sync.Mutex
	grow  func(call string) int
	sizes map[string]int
	ends  []sessionEnd
}

// sessionEnd is one call of a growing session: its name, the session, whether the call resumed it, and whether the call stopped at the cap.
type sessionEnd struct {
	call, session   string
	resumed, capped bool
}

// growSessions puts the sizes of the sessions over the answers of the rig.
func growSessions(rig *agentRig, grow func(call string) int) *growingSessions {
	sessions := &growingSessions{grow: grow, sizes: map[string]int{}}
	inner := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result { return sessions.end(request, inner(request)) }

	return sessions
}

func (s *growingSessions) end(request AgentRequest, done agent.Result) agent.Result {
	s.mu.Lock()
	defer s.mu.Unlock()

	call := withoutStepNumber(request.Call)

	done.Session = request.Resume
	if done.Session == "" {
		done.Session = "session-of-" + strings.TrimPrefix(request.Call, "agent:")
	}

	s.sizes[done.Session] += s.grow(call)

	capped := request.MaxContextPercent > 0 && s.sizes[done.Session]*100 >= request.MaxContextPercent*sessionWindow
	if capped {
		done.Outcome = agent.OutcomeContextCap
	}

	s.ends = append(s.ends, sessionEnd{call: call, session: done.Session, resumed: request.Resume != "", capped: capped})

	return done
}

// fixes lists the fix calls that ended, in order. The note steps are not in it.
func (s *growingSessions) fixes() []sessionEnd {
	s.mu.Lock()
	defer s.mu.Unlock()

	var out []sessionEnd

	for _, end := range s.ends {
		if fixStep.MatchString(end.call) {
			out = append(out, end)
		}
	}

	return out
}

// growth gives a size to the sweep, to each fix and to every other call. The sweep and the implement step share one session, so the sweep decides how full it is before the first fix.
func growth(sweep, fix int) func(call string) int {
	return func(call string) int {
		switch {
		case call == "agent:implement-sweep":
			return sweep
		case fixStep.MatchString(call):
			return fix
		}

		return 0
	}
}

// fourFixes runs the example with four fixes over the growing sessions. A hold is answered, so a run that holds ends too.
func fourFixes(t *testing.T, grow func(call string) int) (*growingSessions, *agentRig, *fakeWriter, error) {
	t.Helper()

	rig, file := exampleRig(t, changesThrough(fourFixReviews))
	writer := newFakeWriter()
	rig.h.writer = writer
	sessions := growSessions(rig, grow)
	engine := rig.h.engine(t)

	_, err := answerHoldsWhileRunning(t, rig.h, handoffFinish, func() (ItemResult, error) { return runPipeline(engine, file) })

	return sessions, rig, writer, err
}

// The implement session has no room for a fix. Each of the four fixes ends in a session with room, no session that stopped is resumed by a later fix, and the item never goes on hold.
func TestExampleHandoff_FourFixesAfterAFullImplementSessionEachEndInASessionWithRoom(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		grow  int
		stops int
	}{
		"the replacement has room for the later fixes": {grow: 30, stops: 1},
		"no session has room for a second fix":         {grow: 90, stops: 4},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			sessions, rig, writer, err := fourFixes(t, growth(150, tc.grow))

			require.NoError(t, err)
			assert.Empty(t, writer.notes, "the item does not go on hold")

			full := map[string]bool{}
			done := 0

			for _, fix := range sessions.fixes() {
				assert.False(t, full[fix.session], "%s resumes the session %s, which stopped at the cap before", fix.call, fix.session)

				if fix.capped {
					full[fix.session] = true

					assert.True(t, fix.resumed, "only a resumed session has no room")

					continue
				}

				done++
			}

			assert.Equal(t, 4, done, "each fix ends in a session with room")
			assert.Len(t, full, tc.stops)

			for _, request := range rig.h.agents.seen() {
				if handoffFresh.MatchString(withoutStepNumber(request.Call)) {
					assert.Contains(t, request.Prompt, "## Hand-off from the agent before you", "the fresh session gets the hand-over note")
					assert.Contains(t, request.Prompt, "all done", "the note holds what the agent said")
				}
			}
		})
	}
}

// A session with room is resumed by each fix, as before.
func TestExampleHandoff_AnImplementSessionWithRoomIsResumedByEachFix(t *testing.T) {
	t.Parallel()

	sessions, _, writer, err := fourFixes(t, growth(20, 20))

	require.NoError(t, err)
	assert.Empty(t, writer.notes)

	fixes := sessions.fixes()
	require.Len(t, fixes, 4)

	for _, fix := range fixes {
		assert.True(t, fix.resumed, fix.call)
		assert.Equal(t, fixes[0].session, fix.session, fix.call)
	}
}

// A fix that fills a fresh session is too large: the item goes on hold after the fresh sessions of the step, and the hold names a fresh session as the reason to split.
func TestExampleHandoff_AFixThatFillsAFreshSessionPutsTheItemOnHoldAndRecommendsASplit(t *testing.T) {
	t.Parallel()

	sessions, _, writer, err := fourFixes(t, growth(150, 170))

	require.ErrorContains(t, err, "REFUSE", "after the answer of the owner the item ends at the cap")

	fixes := sessions.fixes()
	require.Len(t, fixes, 4, "the resumed session, then a fresh session and its two replacements")

	for at, fix := range fixes {
		assert.True(t, fix.capped, fix.call)
		assert.Equal(t, at == 0, fix.resumed, fix.call)
	}

	require.Len(t, writer.notes, 1)
	assert.Contains(t, writer.notes[0], "stopped at the context cap and each of its 3 hand-offs did the same.")
	assert.Contains(t, writer.notes[0], "Recommendation: Split the item: a fresh session of this step filled its window")
}

// unmovedHandoff hands off each fix of the loop of unmovedFlow.
func unmovedHandoff(t *testing.T, file string) {
	t.Helper()

	text := string(mustRead(t, file))

	for old, now := range map[string]string{
		"def main(item):\n": "load(\"@beehest//handoff.star\", \"HANDOFF_ITEM_LIMIT\", \"HANDOFF_STEP_LIMIT\", \"handoff_agent\")\n\ndef main(item):\n",
		"    impl = agent(": "    left = {\"left\": HANDOFF_ITEM_LIMIT}\n    impl = agent(",
		", rounds = 3":      ", rounds = 3, fix_agent = lambda **call: handoff_agent(item, left, HANDOFF_STEP_LIMIT, **call)",
	} {
		require.Equal(t, 1, strings.Count(text, old), old)
		text = strings.Replace(text, old, now, 1)
	}

	require.NoError(t, os.WriteFile(file, []byte(text), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), "prompts", "handoff.md"), []byte(handoffNotePrompt), 0o600))
}

// The implement session is full, so the first fix is handed off, and its replacement makes no commit. Whatever the owner answers, the next fix goes on in the session of the replacement.
func TestHandoff_AFixAfterAQuestionGoesOnInTheSessionOfTheFixThatAsked(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]unmovedCase{
		"the answer for the agent": {red: 1, answers: []string{tellAgent, "THE-ANSWER"}},
		"the gate again":           {red: 2, answers: []string{gateAgain}},
		"the review again":         {findings: oneFinding, findingsIn: []int{1, 2}, answers: []string{reviewAgain}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c.fixes = []unmovedFix{{}, {}, {commits: true}}
			rig := newUnmovedRig(t, c)
			unmovedHandoff(t, rig.file)

			sessions := growSessions(rig.agentRig, func(call string) int {
				if call == "agent:implement" {
					return 150
				}

				return growth(0, 30)(call)
			})
			engine := rig.h.engine(t)
			_, questions, err := answerInOrder(t, rig.h, c.answers, func() (ItemResult, error) { return runPipelineOf(engine, testItem, rig.file) })

			require.NoError(t, err)
			assert.Len(t, questions, len(c.answers))
			assert.Contains(t, questions[0], "REPORT-OF-THE-AGENT 2", "the question shows the report of the replacement")

			fixes := sessions.fixes()
			require.Len(t, fixes, 3, "the full session, its replacement and the fix after the answer")
			assert.True(t, fixes[0].capped)
			assert.False(t, fixes[1].resumed)
			assert.False(t, fixes[1].capped)
			assert.Equal(t, fixes[1].session, fixes[2].session)
			assert.False(t, fixes[2].capped)
		})
	}
}
