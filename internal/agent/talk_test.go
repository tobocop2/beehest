package agent_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/exectest"
)

// talkScript is a CLI that takes messages: it records each input line, echoes a line that has a uuid, and gives a result after the lines that turns names.
// A file resultN replaces the result after line N, and a file exit holds its exit code. It ends when its input closes, as Claude Code does.
const talkScript = `#!/bin/bash
here=$(dirname "$0")
if [ "$1" = "--version" ]; then echo "2.9.9 (Claude Code)"; exit 0; fi
echo "$*" > "$here/args"
n=0
turns=$(cat "$here/turns")
while IFS= read -r line; do
  n=$((n + 1))
  printf '%s\n' "$line" >> "$here/stdin"
  case "$line" in *'"uuid":'*) printf '%s\n' "${line%\}},\"isReplay\":true}" ;; esac
  if [ -e "$here/result$n" ]; then cat "$here/result$n"; elif [ "$n" -ge "$turns" ]; then cat "$here/result"; fi
done
echo closed > "$here/end"
if [ -e "$here/exit" ]; then exit "$(cat "$here/exit")"; fi
`

// hangingUpScript is a CLI that closes its input after the prompt and works on for a moment.
const hangingUpScript = `#!/bin/bash
if [ "$1" = "--version" ]; then echo "2.9.9 (Claude Code)"; exit 0; fi
IFS= read -r prompt
exec 0<&-
: > "$(dirname "$0")/hungup"
sleep 1
`

const (
	goodResult = `{"type":"result","subtype":"success","is_error":false,"result":"done"}` + "\n"
	capResult  = `{"type":"result","subtype":"error_max_turns","is_error":true}` + "\n"
	badResult  = `{"type":"result","subtype":"error_during_execution","is_error":true}` + "\n"
)

// follower is a person in a test: the messages that wait, and what the run said about each one.
type follower struct {
	mu       sync.Mutex
	waiting  []agent.Message
	sessions []string
	told     []string
	held     []string
	cut      []string
}

func (f *follower) talk() *agent.Talk {
	return &agent.Talk{
		Due: func(_ context.Context, session string) []agent.Message {
			f.mu.Lock()
			defer f.mu.Unlock()

			f.sessions = append(f.sessions, session)

			return append([]agent.Message(nil), f.waiting...)
		},
		Told: func(id string) { f.note(&f.told, id) },
		Held: func(id, reason string) { f.note(&f.held, id+": "+reason) },
		Cut:  func(id, reason string) { f.note(&f.cut, id+": "+reason) },

		Every: time.Millisecond,
	}
}

func (f *follower) note(list *[]string, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	*list = append(*list, text)
}

func (f *follower) send(id, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.waiting = append(f.waiting, agent.Message{ID: id, Text: text})
}

// newTalkFixture installs a Claude that takes messages and gives the result after that number of input lines.
func newTalkFixture(t *testing.T, turns, result string) (*fixture, *follower) {
	t.Helper()

	f := newFixture(t, "claude", claude.Name, "")
	require.NoError(t, exectest.Write(filepath.Join(f.records, "claude"), talkScript))
	require.NoError(t, os.WriteFile(filepath.Join(f.records, "turns"), []byte(turns), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(f.records, "result"), []byte(result), 0o600))

	person := &follower{}
	f.spec.Talk, f.spec.Timeout = person.talk(), 30*time.Second

	return f, person
}

func TestTalk_ARunThatNobodyTalksToEndsByItself(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, person := newTalkFixture(t, "1", goodResult)

	got := agent.Runner{}.Run(t.Context(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Equal(t, "closed", record(t, f.records, "end"), "the input closes at the result")
	assert.Contains(t, record(t, f.records, "args"), "--input-format stream-json --replay-user-messages")
	assert.JSONEq(t, `{"type":"user","session_id":"","parent_tool_use_id":null,"message":{"role":"user","content":[{"type":"text","text":"do the step\n"}]}}`, record(t, f.records, "stdin"))
	assert.Empty(t, person.told)
}

func TestTalk_AMessageDuringTheRunReachesTheAgentOnceAndTheEchoTellsTheFollower(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, person := newTalkFixture(t, "2", goodResult)
	f.spec.OnStart = func(int, string) { person.send("id-1", "use the blue one") }

	got := agent.Runner{}.Run(t.Context(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)

	lines := strings.Split(record(t, f.records, "stdin"), "\n")
	require.Len(t, lines, 2, "the prompt and one message, however often the run looks")
	assert.Contains(t, record(t, f.records, "args"), "--disallowedTools Agent Task Workflow", "the one start of the CLI denies the subagent tools for each turn")
	assert.Contains(t, lines[1], `"uuid":"id-1"`)
	assert.Contains(t, lines[1], "use the blue one")
	assert.Equal(t, []string{"id-1"}, person.told)
	assert.Empty(t, person.held)
}

func TestTalk_AResultThatReportsACapTakesNoFurtherMessage(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, person := newTalkFixture(t, "1", capResult)
	talk := person.talk()
	talk.Every = time.Hour
	f.spec.Talk = talk
	f.spec.Log = writerFunc(func(line string) {
		if strings.Contains(line, "error_max_turns") {
			person.send("id-1", "too late")
		}
	})

	got := agent.Runner{}.Run(t.Context(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.NotContains(t, record(t, f.records, "stdin"), "too late")
	assert.Empty(t, person.told)
}

func TestTalk_AMessageThatArrivesInTheLastTurnGetsATurnOfItsOwn(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, person := newTalkFixture(t, "1", goodResult)
	sendAtFirstResult(f, person)

	got := agent.Runner{}.Run(t.Context(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Contains(t, record(t, f.records, "stdin"), "one more thing")
	assert.Equal(t, []string{"id-1"}, person.told)
	assert.Empty(t, person.cut)
	assert.False(t, got.KeptFirst, "the turn of the message ended well, so its result is the end of the run")
}

// sendAtFirstResult makes the person send one message when the run logs its first result line, and look for messages at no other time.
func sendAtFirstResult(f *fixture, person *follower) {
	talk := person.talk()
	talk.Every = time.Hour
	f.spec.Talk = talk

	var once sync.Once

	f.spec.Log = writerFunc(func(line string) {
		if strings.Contains(line, `"success"`) {
			once.Do(func() { person.send("id-1", "one more thing") })
		}
	})
}

func TestTalk_ALateTurnThatDoesNotEndWellKeepsTheGoodEndOfTheRun(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for name, test := range map[string]struct{ second, exit, want string }{ //nolint:paralleltest // t.Setenv changes PATH for the process
		"cap":       {second: capResult, exit: "1", want: "reached a cap"},
		"error":     {second: badResult, exit: "1", want: "ended with an error"},
		"crash":     {exit: "3", want: "ended with exit code 3"},
		"no_result": {exit: "0", want: "gave no result"},
	} {
		t.Run(name, func(t *testing.T) {
			f, person := newTalkFixture(t, "1", goodResult)
			require.NoError(t, os.WriteFile(filepath.Join(f.records, "result2"), []byte(test.second), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(f.records, "exit"), []byte(test.exit), 0o600))
			sendAtFirstResult(f, person)

			got := agent.Runner{}.Run(t.Context(), f.spec)

			assert.Equal(t, agent.OutcomeExited, got.Outcome)
			assert.Zero(t, got.ExitCode)
			assert.True(t, got.KeptFirst)
			assert.Contains(t, got.Note, "the work of the step ended well, and the turn for a later message "+test.want)
			assert.Equal(t, []string{"id-1"}, person.told)
			assert.Equal(t, []string{"id-1: " + test.want}, person.cut)
		})
	}
}

func TestTalk_AFirstTurnThatFailsStillFailsTheRun(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, person := newTalkFixture(t, "2", badResult)
	require.NoError(t, os.WriteFile(filepath.Join(f.records, "exit"), []byte("1"), 0o600))

	f.spec.OnStart = func(int, string) { person.send("id-1", "use the blue one") }

	got := agent.Runner{}.Run(t.Context(), f.spec)

	assert.Equal(t, 1, got.ExitCode)
	assert.False(t, got.KeptFirst)
	assert.Empty(t, person.cut)
}

func TestTalk_AStepThatDoesNotEditHoldsTheMessageAndKeepsAPlainPrompt(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "chatter")
	person := &follower{}
	person.send("id-1", "approve it")

	f.spec.Talk, f.spec.NoEdits = person.talk(), true
	f.spec.OnStart = func(int, string) {
		require.Eventually(t, func() bool {
			person.mu.Lock()
			defer person.mu.Unlock()

			return len(person.sessions) > 0
		}, 10*time.Second, time.Millisecond)
	}

	got := agent.Runner{}.Run(t.Context(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Equal(t, "do the step", record(t, f.records, "stdin"))
	assert.NotContains(t, record(t, f.records, "args"), "--input-format")
	assert.Equal(t, []string{"id-1: a step with edits = False takes no message, so that a review stays independent"}, person.held)
	assert.Empty(t, person.told)
}

func TestTalk_ACLIWithNoInputDuringARunGetsTheWaitingMessagesInItsPrompt(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "chatter")
	f.spec.Adapter = deaf{f.spec.Adapter}
	f.spec.Resume = "sess-1"

	person := &follower{}
	person.send("id-1", "use the blue one")
	f.spec.Talk = person.talk()
	f.spec.OnStart = func(int, string) {
		person.send("id-2", "and the red one")
		require.Eventually(t, func() bool {
			person.mu.Lock()
			defer person.mu.Unlock()

			return len(person.held) > 0
		}, 10*time.Second, time.Millisecond)
	}

	got := agent.Runner{}.Run(t.Context(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Equal(t, "do the step\n\n\nuse the blue one", record(t, f.records, "stdin"))
	assert.Equal(t, []string{"id-1"}, person.told)
	assert.Equal(t, []string{"id-2: claude takes no message while it runs"}, person.held)
	assert.Equal(t, "sess-1", person.sessions[0], "the follower learns which session the run resumes")
}

func TestTalk_TheProcessIsReportedBeforeAMessageCountsAsGiven(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "chatter")
	f.spec.Adapter = deaf{f.spec.Adapter}

	person := &follower{}
	person.send("id-1", "use the blue one")
	f.spec.Talk = person.talk()
	f.spec.OnStart = func(int, string) { person.note(&person.told, "the process") }

	got := agent.Runner{}.Run(t.Context(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Equal(t, []string{"the process", "id-1"}, person.told)
}

func TestTalk_ARunThatDoesNotStartTellsNothing(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, person := newTalkFixture(t, "1", goodResult)
	person.send("id-1", "hello")
	require.NoError(t, exectest.Write(filepath.Join(f.records, "claude"), "#!/no/such/shell\n"))

	got := agent.Runner{}.Run(t.Context(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Empty(t, person.told)
	assert.Empty(t, person.held)
}

func TestTalk_ARunThatNeverReadsItsInputStillEndsAtItsLimit(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := newTalkFixture(t, "1", goodResult)
	require.NoError(t, exectest.Write(filepath.Join(f.records, "claude"), "#!/bin/bash\nsleep 30\n"))

	f.spec.Prompt, f.spec.Timeout = strings.Repeat("x", 1<<20), 500*time.Millisecond

	got := agent.Runner{}.Run(t.Context(), f.spec)

	assert.Equal(t, agent.OutcomeTimedOut, got.Outcome)
}

func TestTalk_ARunThatEndsBeforeItReadsAMessageTellsNothing(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, person := newTalkFixture(t, "1", goodResult)
	require.NoError(t, exectest.Write(filepath.Join(f.records, "claude"), hangingUpScript))

	f.spec.OnStart = func(int, string) {
		require.Eventually(t, func() bool {
			_, err := os.Stat(filepath.Join(f.records, "hungup"))

			return err == nil
		}, 10*time.Second, time.Millisecond)
		person.send("id-1", "hello")
	}

	got := agent.Runner{}.Run(t.Context(), f.spec)

	assert.Equal(t, agent.OutcomeExited, got.Outcome)
	assert.Empty(t, person.told)
}

// deaf is an adapter whose CLI takes no input during a run.
type deaf struct{ agent.Adapter }

func (d deaf) Profile() agent.Profile {
	p := d.Adapter.Profile()
	p.Input = nil

	return p
}

// writerFunc gives each write to a function as text.
type writerFunc func(text string)

func (w writerFunc) Write(data []byte) (int, error) {
	w(string(data))

	return len(data), nil
}
