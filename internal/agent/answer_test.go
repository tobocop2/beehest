package agent_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
)

func TestWithAnswer_OnlyARunThatMayNotEditAndHasAnOutputFileAnswersWithTheOutputs(t *testing.T) {
	t.Parallel()

	write := []string{"/state/output.json"}
	cases := map[string]struct {
		in   agent.LaunchInput
		file string
	}{
		"no edits and an output file": {agent.LaunchInput{Write: write}, "/state/output.json"},
		"no edits and no output file": {agent.LaunchInput{}, ""},
		"edits and an output file":    {agent.LaunchInput{Write: write, Edits: true}, ""},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			launch := agent.Launch{Args: []string{"--x"}}
			got := launch.WithAnswer(tc.in)

			assert.Equal(t, []string{"--x"}, got.Args)
			assert.Equal(t, tc.file, got.AnswerFile)

			if tc.file == "" {
				assert.Equal(t, launch, got, "the launch does not change")

				return
			}

			assert.Contains(t, got.PromptEnd, "alone on the last line")
			assert.Contains(t, got.PromptEnd, tc.file, "the prompt of the step names this file, so the text names it too")
		})
	}
}

func TestRunner_TheResultNamesTheFileThatTheAnswerFills(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := launchFixture(t, launchAdapter{Adapter: claude.New(nil), launch: promptLaunch(agent.Launch{AnswerFile: "/state/output.json"})})

	got := agent.Runner{}.Run(t.Context(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Equal(t, "/state/output.json", got.AnswerFile)
}

func TestAnswer_IsTheLastLineOnlyWhenItIsAJSONObjectOfAFinishedRun(t *testing.T) {
	t.Parallel()

	const verdict = `{"verdict":"approve"}`

	cases := map[string]struct {
		result agent.Result
		want   string
	}{
		"the object alone":        {agent.Result{Outcome: agent.OutcomeExited, Text: verdict}, verdict},
		"text before the object":  {agent.Result{Outcome: agent.OutcomeExited, Text: "a.go:1 is wrong\n\n" + verdict}, verdict},
		"blank lines after it":    {agent.Result{Outcome: agent.OutcomeExited, Text: "text\n  " + verdict + " \r\n\n"}, verdict},
		"text after the object":   {agent.Result{Outcome: agent.OutcomeExited, Text: verdict + "\ndone"}, ""},
		"text on the same line":   {agent.Result{Outcome: agent.OutcomeExited, Text: "verdict: " + verdict}, ""},
		"an object in a fence":    {agent.Result{Outcome: agent.OutcomeExited, Text: "```\n" + verdict + "\n```"}, ""},
		"a list":                  {agent.Result{Outcome: agent.OutcomeExited, Text: `["approve"]`}, ""},
		"null":                    {agent.Result{Outcome: agent.OutcomeExited, Text: "null"}, ""},
		"a part of an object":     {agent.Result{Outcome: agent.OutcomeExited, Text: `{"verdict":`}, ""},
		"no text":                 {agent.Result{Outcome: agent.OutcomeExited}, ""},
		"another exit code":       {agent.Result{Outcome: agent.OutcomeExited, ExitCode: 1, Text: verdict}, ""},
		"a run that a cap ended":  {agent.Result{Outcome: agent.OutcomeTurnCap, Text: verdict}, ""},
		"a run that a limit held": {agent.Result{Outcome: agent.OutcomeLimited, Text: verdict}, ""},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tc.result.AnswerFile = "/state/output.json"

			assert.Equal(t, tc.want, tc.result.Answer())
		})
	}
}

func TestAnswer_IsEmptyForAResultThatNamesNoFile(t *testing.T) {
	t.Parallel()

	assert.Empty(t, agent.Result{Outcome: agent.OutcomeExited, Text: "{}"}.Answer())
}
