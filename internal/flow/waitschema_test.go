package flow

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"
)

const priceFlow = `def main(item):
    r = wait(name = "ask", question = "How many cents?", schema = {"type": "integer", "minimum": 0})
    if r.answer != "500":
        fail("WRONG ANSWER " + r.answer)
`

func TestAsked_ReadsAnAnswerAsOneJSONDocumentOrAsText(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		text, schema string
		fits         bool
	}{
		"a number for an integer":      {"500", `{"type": "integer"}`, true},
		"text for an integer":          {"500 cents", `{"type": "integer"}`, false},
		"a fraction for an integer":    {"5.5", `{"type": "integer"}`, false},
		"below the minimum":            {"-3", `{"type": "integer", "minimum": 0}`, false},
		"text that is not JSON":        {"redo 3: a note", `{"type": "string"}`, true},
		"a number as text":             {"500", `{"type": "string"}`, true},
		"a JSON string":                {`"500"`, `{"type": "string"}`, true},
		"a member of an enum":          {"a", `{"enum": ["a", "b"]}`, true},
		"a non-member of an enum":      {"c", `{"enum": ["a", "b"]}`, false},
		"an object with a property":    {`{"n": 3}`, `{"type": "object", "required": ["n"]}`, true},
		"an object with no property":   {`{}`, `{"type": "object", "required": ["n"]}`, false},
		"text for a boolean":           {"yes", `{"type": "boolean"}`, false},
		"a JSON boolean":               {"true", `{"type": "boolean"}`, true},
		"no schema":                    {"anything", ``, true},
		"an empty schema takes a text": {"anything", `{}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := Asked{Schema: json.RawMessage(test.schema)}.refusesText(test.text)

			if test.fits {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, errRefusedAnswer)
			assert.Contains(t, err.Error(), "does not fit the schema of the wait")
		})
	}
}

func TestAsked_NamesTheReadingThatAJSONTextFailed(t *testing.T) {
	t.Parallel()

	err := Asked{Schema: json.RawMessage(`{"type": "integer", "minimum": 0}`)}.refusesText("-3")

	require.Error(t, err)
	assert.Contains(t, err.Error(), `"-3" does not fit the schema of the wait`)
	assert.NotContains(t, err.Error(), "got string", "a text that is JSON gives the reason of its JSON reading")
}

func TestAsked_ASchemaThatDoesNotCompileRefusesEveryAnswer(t *testing.T) {
	t.Parallel()

	err := Asked{Schema: json.RawMessage(`{"type": "nonsense"}`)}.refusesText("1")

	require.ErrorIs(t, err, errRefusedAnswer)
	assert.Contains(t, err.Error(), "the schema of the wait is not valid")
}

func TestAsked_ASchemaAloneMakesTheWaitAddressed(t *testing.T) {
	t.Parallel()

	assert.False(t, waitPlan{}.addressed())
	assert.True(t, waitPlan{asked: Asked{Schema: json.RawMessage(`{}`)}}.addressed())
}

func TestReply_RefusesAnAnswerThatFailsTheSchema(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.flowIs(t, priceFlow)
	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	done := runInBackground(engine, testItem)
	waitOn(t, ownerAsks(t, harness))
	waitOn(t, waiting[struct{}]{what: "the run to show the schema", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) {
		asked := askedOf(t, client)

		return struct{}{}, asked != nil && len(asked.Schema) > 0, nil
	}})

	assert.JSONEq(t, `{"type": "integer", "minimum": 0}`, string(askedOf(t, client).Schema))

	require.ErrorContains(t, client.Reply(testItem, Reply{Text: "500 cents"}), `the wait refuses this answer: "500 cents" does not fit the schema of the wait`)
	require.ErrorContains(t, client.Reply(testItem, Reply{Text: "-3"}), "does not fit the schema of the wait")

	select {
	case <-done:
		require.FailNow(t, "a refused answer ended the wait")
	default:
	}

	require.NoError(t, client.Reply(testItem, Reply{Text: "500"}))
	require.NoError(t, receive(t, done).err)
}

func TestWaitSchema_DropsAVoiceThatFailsTheSchema(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.flowIs(t, priceFlow)
	engine := launchedWith(t, harness, func(deps *Deps) { deps.Clock.OwnerWait = 20 * time.Millisecond })
	client := harness.client(t, testVersion)

	done := runInBackground(engine, testItem)
	waitOn(t, ownerAsks(t, harness))
	waitOn(t, waiting[struct{}]{what: "the run to show who it asks", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) { return struct{}{}, askedOf(t, client) != nil, nil }})

	// An older client sends an answer that the schema refuses. The run drops it and keeps waiting.
	require.NoError(t, sendAnswerEnvelope(t.Context(), client.inbox, testRun, voice{Wait: askedOf(t, client).Wait, Text: "500 cents"}))

	before, err := runOfEngine(t, engine).windowsEnded()
	require.NoError(t, err)
	waitOn(t, windowsEndedBy(runOfEngine(t, engine), before+3))

	select {
	case <-done:
		require.FailNow(t, "the wait took a voice that fails the schema")
	default:
	}

	require.NoError(t, client.Reply(testItem, Reply{Text: "500"}))
	require.NoError(t, receive(t, done).err)
}

func TestDryRun_AFixtureAnswerIsCheckedAgainstTheSchemaAndNotAgainstTheChoices(t *testing.T) {
	t.Parallel()

	text := "def main(item):\n    r = wait(name = \"w\", question = \"q\", timeout = \"1h\", choices = [\"1\", \"2\"], schema = {\"type\": \"integer\", \"minimum\": 2})\n    pass\n"

	out, err := dryWithFixture(t, text, `{"wait:w": {"answer": "7"}}`)
	require.NoError(t, err, out, "7 is no choice and the dry run does not check choices")

	out, err = dryWithFixture(t, text, `{"wait:w": {"answer": "1"}}`)
	assert.Contains(t, failureText(t, out, err), "does not fit the schema of the wait")

	out, err = dryWithFixture(t, text, `{"wait:w": {"timed_out": true}}`)
	require.NoError(t, err, out, "a wait that timed out has no answer to check")
}

func TestWaitPlan_AskRefusesASchemaThatIsNotADict(t *testing.T) {
	t.Parallel()

	var plan waitPlan

	require.ErrorContains(t, plan.ask(waitKeywords{schema: starlark.String("integer")}, false), "schema must be a JSON Schema dict")
	assert.Empty(t, plan.asked.Schema)

	require.NoError(t, plan.ask(waitKeywords{}, false))
	assert.Empty(t, plan.asked.Schema, "a wait with no schema checks no answer")
}
