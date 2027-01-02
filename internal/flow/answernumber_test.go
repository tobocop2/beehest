package flow

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

func TestChosenBy_ANumberNamesAChoiceUnlessTheTextIsAChoice(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		choices []string
		text    string
		want    string
	}{
		"number":                    {choices: []string{"yes", "no"}, text: "2", want: "no"},
		"full_text":                 {choices: []string{"yes", "no"}, text: "no", want: "no"},
		"a_choice_that_is_a_number": {choices: []string{"2", "1"}, text: "2", want: "2"},
		"number_of_number_choices":  {choices: []string{"3", "5"}, text: "2", want: "5"},
		"zero":                      {choices: []string{"yes", "no"}, text: "0", want: "0"},
		"over_the_count":            {choices: []string{"yes", "no"}, text: "3", want: "3"},
		"leading_zero":              {choices: []string{"yes", "no"}, text: "02", want: "02"},
		"sign":                      {choices: []string{"yes", "no"}, text: "+2", want: "+2"},
		"no_choices":                {text: "2", want: "2"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, Asked{Choices: test.choices}.chosenBy(test.text))
		})
	}
}

const numberedFlow = `def main(item):
    r = wait(name = "ask", question = "Ship it?", choices = ["yes", "no, not yet"])
    if r.answer != "no, not yet":
        fail("WRONG ANSWER " + r.answer)
    agent(name = "next", prompt = "prompts/work.md", model = "m")
`

func TestReply_ANumberPicksTheChoiceAndTheNoteReachesTheNextAgentStep(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.flowIs(t, numberedFlow)

	var got []agent.Message

	harness.agents.talk = func(ctx context.Context, request AgentRequest) { got = request.Talk.Due(ctx, "") }

	engine := harness.engine(t)
	client := harness.client(t, testVersion)
	done := runInBackground(engine, testItem)
	waitOn(t, ownerAsks(t, harness))

	refused := client.Reply(testItem, Reply{Text: "3", Note: "never stored"})
	require.ErrorIs(t, refused, errRefusedAnswer)
	require.Regexp(t, `: "3" is not one of the choices\. Answer with 1-[a-z]{4} \(yes\) or 2-[a-z]{4} \(no, not yet\)\. The open question is "Ship it\?"\.$`, refused.Error())
	choice, err := client.Answer(testItem, Reply{Text: "2", Note: "only after the release", Key: strings.Repeat("k", 64)})
	require.NoError(t, err)
	require.Equal(t, "no, not yet", choice)
	require.NoError(t, receive(t, done).err)

	require.Len(t, got, 1)
	assert.Contains(t, got[0].Text, "The answer to the question of this run is \"no, not yet\". The note with the answer is:\nonly after the release")
}

func TestReply_ANoteThatNoAgentCanTakeKeepsTheAnswerUnsent(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.flowIs(t, "def worker(item):\n    wait(name = \"held\", question = \"Child?\")\n\n"+
		"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\", name = \"fan\")\n    wait(name = \"ask\", question = \"Go?\")\n    gather(runs, name = \"fan\", failure = \"return\")\n")
	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	runInBackground(engine, testItem)
	pollRunState(t, client, runID("21", 1), runRunning)

	asks := func(info RunInfo) bool { return info.Item == testItem && info.Question == "Go?" }

	waitOn(t, waiting[struct{}]{what: "the run of the item to ask", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) {
		infos, err := client.Status()

		return struct{}{}, slices.ContainsFunc(infos, asks), err
	}})

	require.ErrorIs(t, client.Reply(testItem, Reply{Text: "go", Note: "n"}), errNoOwnAgent)

	infos, err := client.Status()
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(infos, asks), "the refused answer does not end the wait")
}
