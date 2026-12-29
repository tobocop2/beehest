package opencode_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// The recorded command of background-2x.jsonl: its id, and the time at which it went to the background.
const (
	recordedShell  = "sh_2bcae8548001JQ0rb2l65wfnZ6"
	recordedBehind = 1798461883987
)

// answeredNote is the start of the note of a run that ended while a command was in the background.
const answeredNote = "the agent gave its answer, so the step ended"

// ownExit is the exit code of the fake CLI that ends by itself after its lines. A run that beehest ended has the code 0.
const ownExit = 3

// answerFile is the output file of a run: its text, and its age against the command that went to the background. An empty text is no file.
type answerFile struct {
	text  string
	after time.Duration
}

// wholeAnswer is an answer that the agent wrote after the command went to the background.
func wholeAnswer() answerFile { return answerFile{text: `{"verdict":"approve"}`, after: time.Second} }

// shellID is the id of a command in the lines of OpenCode.
var shellID = regexp.MustCompile(`sh_\w+`)

// jobsAnswer is the job list of a server that still runs each command that the lines name.
func jobsAnswer(lines []string) string {
	ids := shellID.FindAllString(strings.Join(lines, "\n"), -1)
	slices.Sort(ids)

	var jobs []string
	for _, id := range slices.Compact(ids) {
		jobs = append(jobs, `{"kind":"shell","id":"`+id+`","status":"running"}`)
	}

	return `{"data":[` + strings.Join(jobs, ",") + `]}`
}

// answeredRun plays the lines as OpenCode 2.6.7 whose server names each command of the lines and no session that works, then does the command end, in a run
// with the output file. The quiet time after an answer and the time to the second ask pass at once, and the second result says whether the quiet time started.
func answeredRun(t *testing.T, lines []string, answer answerFile, end string, change func(*agent.Spec)) (agent.Result, bool) {
	t.Helper()

	var quiet atomic.Bool

	runner := agent.Runner{AfterFunc: func(limit time.Duration, fire func()) agent.Timer {
		if limit == 5*time.Minute {
			quiet.Store(true)
		}

		if limit == 5*time.Minute || limit == 5*time.Second {
			limit = 0
		}

		return time.AfterFunc(limit, fire)
	}}

	dir := t.TempDir()
	stream, output := filepath.Join(dir, "stream"), filepath.Join(dir, "output.json")
	require.NoError(t, os.WriteFile(stream, []byte(strings.Join(lines, "\n")+"\n"), 0o600))

	if answer.text != "" {
		written := time.UnixMilli(recordedBehind).Add(answer.after)
		require.NoError(t, os.WriteFile(output, []byte(answer.text), 0o600))
		require.NoError(t, os.Chtimes(output, written, written))
	}

	script := "#!/bin/sh\n" + answersVersion("2.6.7") + "case \"$3\" in\n/api/experimental/job) echo '" + jobsAnswer(lines) + "'; exit 0 ;;\n/api/session/active) echo '{\"data\":{}}'; exit 0 ;;\nesac\ncat > /dev/null\ncat '" + stream + "'\n" + end + "\n"

	got := scriptedRunOf(t, runner, script, func(s *agent.Spec) {
		s.Write, s.Timeout = []string{output}, 30*time.Second
		change(s)
	})

	return got, quiet.Load()
}

func TestRun_AStepWithItsAnswerEndsWhileOpenCodeWaitsForACommandInTheBackground(t *testing.T) {
	t.Parallel()

	recorded := fixtureLines(t, "background-2x.jsonl")
	last := len(recorded) - 1
	priced := append([]string{}, recorded...)
	priced[last-1] = strings.Replace(priced[last-1], `"cost":0,`, `"cost":0.25,`, 1)
	lateEnd := append(append([]string{}, priced[:last-1]...), priced[last], priced[last-1])

	for name, row := range map[string]struct {
		lines  []string
		answer answerFile
	}{
		"the line of the wait comes last":                  {priced, wholeAnswer()},
		"the end of the turn comes after the wait":         {lateEnd, wholeAnswer()},
		"no line of a wait":                                {priced[:last], wholeAnswer()},
		"an answer that the step then refuses":             {priced, answerFile{text: `{}`, after: time.Second}},
		"an answer with space around it":                   {priced, answerFile{text: "\n {} \n", after: time.Second}},
		"an answer one millisecond younger than the shell": {priced, answerFile{text: `{}`, after: time.Millisecond}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, _ := answeredRun(t, row.lines, row.answer, "exec sleep 300", func(*agent.Spec) {})

			assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
			assert.Zero(t, got.ExitCode)
			assert.Contains(t, got.Note, answeredNote)
			assert.InDelta(t, 0.25, got.Streamed, 1e-9, "the cost of the last turn counts")
		})
	}
}

// nightLines are the tool calls of the review that did not end on 2026-12-28, in their order, and the end of its last turn. The file has one line for each call:
// its end in milliseconds, its tool, its state and the id of a command that went to the background, or "-".
func nightLines(t *testing.T) []string {
	t.Helper()

	recorded := fixtureLines(t, "background-2x.jsonl")
	last := len(recorded) - 1

	var lines []string

	for _, call := range fixtureLines(t, "night-2x.tsv") {
		field := strings.Split(call, "\t")
		require.Len(t, field, 4)
		require.Equal(t, "completed", field[2])

		line := strings.Replace(recorded[4], `"tool":"shell"`, `"tool":"`+field[1]+`"`, 1)
		if field[3] != "-" {
			line = strings.ReplaceAll(recorded[1], recordedShell, field[3])
		}

		at := strconv.FormatInt(lineTime(t, line).UnixMilli(), 10)
		lines = append(lines, recorded[0], strings.Replace(line, `"timestamp":`+at, `"timestamp":`+field[0], 1))
	}

	return append(lines, recorded[last-1])
}

func TestRun_TheReviewThatDidNotEndInTheNightEnds(t *testing.T) {
	t.Parallel()

	lines := nightLines(t)
	text := strings.Join(lines, "\n")
	require.Equal(t, 3, strings.Count(text, `"tool":"execute"`))
	require.Len(t, shellID.FindAllString(jobsAnswer(lines), -1), 3, "three commands went to the background")

	// The review copied its answer into place at 11:54:31.783Z.
	answer := answerFile{text: `{"verdict":"approve"}`, after: time.UnixMilli(1798458871783).Sub(time.UnixMilli(recordedBehind))}

	got, _ := answeredRun(t, lines, answer, "exec sleep 300", func(*agent.Spec) {})

	assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Zero(t, got.ExitCode)
	assert.Contains(t, got.Note, answeredNote)
}

func TestRun_ASessionThatStillNeedsItsCommandIsNotEnded(t *testing.T) {
	t.Parallel()

	recorded := fixtureLines(t, "background-2x.jsonl")
	last := len(recorded) - 1
	with := func(i int, old, text string) []string {
		lines := append([]string{}, recorded...)
		require.Contains(t, lines[i], old)
		lines[i] = strings.ReplaceAll(lines[i], old, text)

		return lines
	}
	// A second command goes to the background one minute after the first one, and OpenCode still names the first one alone.
	second := strings.ReplaceAll(strings.ReplaceAll(recorded[1], recordedShell, "sh_second"), "1798461883987", "1798461943987")
	twoCommands := append([]string{recorded[0], recorded[1], second}, recorded[2:]...)

	for name, row := range map[string]struct {
		lines  []string
		answer answerFile
		change func(*agent.Spec)
	}{
		"no answer":                        {lines: recorded},
		"an answer that is not whole":      {lines: recorded, answer: answerFile{text: `{"verdict":`, after: time.Second}},
		"an answer that is no object":      {lines: recorded, answer: answerFile{text: `[]`, after: time.Second}},
		"an answer older than the command": {lines: recorded, answer: answerFile{text: `{}`, after: -time.Second}},
		"an answer as old as the command":  {lines: recorded, answer: answerFile{text: `{}`}},
		"an answer older than one command": {lines: twoCommands, answer: wholeAnswer()},
		"a step that declares no outputs":  {lines: recorded, answer: wholeAnswer(), change: func(s *agent.Spec) { s.Write = nil }},
		"a last turn that failed":          {lines: with(last-1, `"stop"`, `"length"`), answer: wholeAnswer()},
		"a turn that is not over":          {lines: append(append([]string{}, recorded[:last-3]...), recorded[last]), answer: wholeAnswer()},
		"no command in the background":     {lines: append([]string{recorded[0]}, recorded[2:]...), answer: wholeAnswer()},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			change := row.change
			if change == nil {
				change = func(*agent.Spec) {}
			}

			got, quiet := answeredRun(t, row.lines, row.answer, "exit 3", change)

			assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
			assert.Equal(t, ownExit, got.ExitCode, "the CLI ended by itself")
			assert.NotContains(t, got.Note, answeredNote)
			assert.False(t, quiet, "no quiet time starts")
		})
	}
}

func TestRun_ASessionThatWaitsForItsCommandWorksOnWhenTheCommandEnds(t *testing.T) {
	t.Parallel()

	got, quiet := answeredRun(t, fixtureLines(t, "background-ends-2x.jsonl"), answerFile{}, "exit 0", func(*agent.Spec) {})

	assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Zero(t, got.ExitCode)
	assert.Empty(t, got.Note)
	assert.False(t, quiet, "no quiet time starts")
}

// The last line passes the cap on dollars, and the answer would end the run on the same line.
func TestRun_ACapOnTheLineThatEndsTheTurnWins(t *testing.T) {
	t.Parallel()

	recorded := fixtureLines(t, "background-2x.jsonl")
	last := len(recorded) - 1
	priced := strings.Replace(recorded[last-1], `"cost":0,`, `"cost":0.25,`, 1)
	lines := append(append([]string{}, recorded[:last-1]...), recorded[last], priced)

	got, _ := answeredRun(t, lines, wholeAnswer(), "exec sleep 300", func(s *agent.Spec) { s.MaxBudget = 0.1 })

	assert.Equal(t, agent.OutcomeBudgetCap, got.Outcome, got.Note)
	assert.NotContains(t, got.Note, answeredNote)
}
