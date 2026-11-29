package flow

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// These tests run an item through the review loop of the example. Every agent answer holds foreignAgentMarker, as if the agent quoted the account that steered it,
// and the title and the body of the item hold foreignItemMarker. For a foreign item no write under the credential of the owner holds either marker. For an owner item the agent text still reaches the write.

// foreignAgentMarker is the text that the agents of the run quote from the other account.
const foreignAgentMarker = "AGENT-QUOTES-THE-OTHER-ACCOUNT"

// foreignItemMarker is in the title and the body of the item, as the other account wrote them.
const foreignItemMarker = "ITEM-TEXT-OF-THE-OTHER-ACCOUNT"

const foreignHoldNote = `{"question":"` + foreignAgentMarker + `","options":["` + foreignAgentMarker + ` one","` + foreignAgentMarker + ` two"],"recommendation":"` + foreignAgentMarker + `"}`

const foreignUncaused = `[{"id":"red-a","title":"` + foreignAgentMarker + `","body":"` + foreignAgentMarker + `","found":"` + foreignAgentMarker + `","severity":"P2","operator":false}]`

// foreignWriteRun is a rig of one scenario with its tracker writer and the workflow file.
type foreignWriteRun struct {
	rig    *agentRig
	writer *fakeWriter
	file   string
}

// foreignWriteCase is one writer of the example. fixed is the part of the fixed sentence that the writer posts for a foreign item.
type foreignWriteCase struct {
	name  string
	fixed string
	build func(t *testing.T) foreignWriteRun
}

func foreignWriteCases() []foreignWriteCase {
	withWriter := func(rig *agentRig, file string) foreignWriteRun {
		writer := newFakeWriter()
		rig.h.writer = writer

		return foreignWriteRun{rig: rig, writer: writer, file: file}
	}

	return []foreignWriteCase{
		{"a rejected review", "The review rejected the change", func(t *testing.T) foreignWriteRun {
			t.Helper()

			rig, file := exampleRig(t, func(int) string { return "reject" })

			return withWriter(rig, file)
		}},
		{"an approval with the plan", "The plan is in the run record, not here", func(t *testing.T) foreignWriteRun {
			t.Helper()

			rig, file := exampleRig(t, func(int) string { return "approve" })

			return withWriter(rig, file)
		}},
		{"an approval with wontfix findings", "The review accepted 1 findings as wontfix", func(t *testing.T) foreignWriteRun {
			t.Helper()

			findings := `[{"id":"","severity":"blocking","path":"a.go","text":"` + foreignAgentMarker + `"}]`
			rig, file := exampleRigWithFindings(t, changesThrough(1), findingsOf(map[int]string{1: findings}))
			wontfixOnTheFirstFix(rig, `[{"id":"f-1","reason":"`+foreignAgentMarker+`"}]`)

			return withWriter(rig, file)
		}},
		{"a hold note of the implement lane", "Needs the owner. The question", func(t *testing.T) foreignWriteRun {
			t.Helper()

			rig, writer, file := holdingRig(t, "implement", foreignHoldNote, "changes", 1)

			return foreignWriteRun{rig: rig.agentRig, writer: writer, file: file}
		}},
		{"a hold note of a fix lane", "Needs the owner. The question", func(t *testing.T) foreignWriteRun {
			t.Helper()

			rig, writer, file := holdingRig(t, "fix", foreignHoldNote, "changes", 1)

			return foreignWriteRun{rig: rig.agentRig, writer: writer, file: file}
		}},
		{"a design decision", "A design step decided on the mechanism", func(t *testing.T) foreignWriteRun {
			t.Helper()

			rig, file := exampleRigWithDesign(t, alwaysChanges, noFindings, sameMechanism, `{"decision":"replace","reason":"`+foreignAgentMarker+`"}`)

			return withWriter(rig, file)
		}},
		{"an uncaused red", "The review loop left 1 findings open", func(t *testing.T) foreignWriteRun {
			t.Helper()

			base, file := exampleRig(t, approveAfter(1))
			rig, writer := uncausedRig(t, base, map[string]string{"implement": foreignUncaused})

			return foreignWriteRun{rig: rig.agentRig, writer: writer.fakeWriter, file: file}
		}},
	}
}

// foreignWrites is every write of the run under the credential of the owner: the tracker comments and items, the pull request comments and the pull request opened.
func foreignWrites(run foreignWriteRun) []string {
	run.writer.mu.Lock()
	defer run.writer.mu.Unlock()

	writes := append([]string{}, run.writer.notes...)
	writes = append(writes, run.writer.created...)
	writes = append(writes, run.rig.h.forge.notes...)

	return append(writes, run.rig.h.forge.opened...)
}

// foreignHits counts the writes that hold the marker.
func foreignHits(writes []string, marker string) int {
	hits := 0

	for _, write := range writes {
		if strings.Contains(write, marker) {
			hits++
		}
	}

	return hits
}

// runForeignWrite runs the item of the scenario. A foreign item has a contributor as the author of its issue and runs in the sandbox on a host that passes the check.
func runForeignWrite(t *testing.T, test foreignWriteCase, foreign bool) foreignWriteRun {
	t.Helper()

	run := test.build(t)
	rig := run.rig
	rig.h.items = &fakeItems{fields: map[string]string{"id": testItem, "title": "a title " + foreignItemMarker, "body": foreignItemMarker}}

	inner := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		done := inner(request)
		done.Text = foreignAgentMarker

		return done
	}

	mode := modeOff()

	if foreign {
		rig.h.preflight = &originReads{fakePreflight: &fakePreflight{}, answers: []originAnswer{originOf("issue", "CONTRIBUTOR")}}
		rig.h.hosts = failingHosts{}
		mode = RunSandbox(model.SandboxOn)
	}

	engine := rig.h.engine(t)
	in, err := pinnedInput(engine.checker, testItem, testProject, run.file, mode)
	require.NoError(t, err)

	in.Entry = "pipeline"
	_, err = engine.run(in)
	require.NoError(t, err, "the run must end: a run that fails is a broken instrument, not a result")

	return run
}

func TestExampleForeign_AForeignItemGetsNoAgentTextAndNoItemTextInAnyWriteUnderTheOwnersCredential(t *testing.T) {
	t.Parallel()

	for _, test := range foreignWriteCases() {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			writes := foreignWrites(runForeignWrite(t, test, true))

			require.NotEmpty(t, writes, "control: the scenario writes something under the owner's credential, so an empty list is not a pass")
			assert.Zero(t, foreignHits(writes, foreignAgentMarker), "no write holds the text of the agents: %q", writes)
			assert.Zero(t, foreignHits(writes, foreignItemMarker), "no write holds the title or the body of the foreign item: %q", writes)
			assert.Positive(t, foreignHits(writes, test.fixed), "the writer posts its fixed sentence: %q", writes)
		})
	}
}

func TestExampleForeign_AnOwnerItemKeepsTheAgentTextInItsWrites(t *testing.T) {
	t.Parallel()

	for _, test := range foreignWriteCases() {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			writes := foreignWrites(runForeignWrite(t, test, false))

			assert.Positive(t, foreignHits(writes, foreignAgentMarker), "the owner's own item keeps the text of the agents in its writes: %q", writes)
			assert.Zero(t, foreignHits(writes, test.fixed), "the owner's own item gets no fixed sentence of a foreign item: %q", writes)
		})
	}
}

func TestExampleForeign_AForeignItemOpensTheDraftWithItsIdAndTheOwnersItemKeepsItsText(t *testing.T) {
	t.Parallel()

	foreign := runForeignWrite(t, foreignWriteCases()[1], true)
	owner := runForeignWrite(t, foreignWriteCases()[1], false)

	assert.Equal(t, []string{"Work on o/r#" + testItem}, openedTitles(foreign), "a foreign item opens the draft with its id as the title")
	assert.Equal(t, []string{"a title " + foreignItemMarker}, openedTitles(owner), "an owner item opens the draft with its own title")
	assert.Zero(t, foreignHits(foreign.rig.h.forge.opened, foreignItemMarker), "no part of the draft of a foreign item is the text of the issue")
	assert.Positive(t, foreignHits(owner.rig.h.forge.opened, foreignItemMarker), "the draft of an owner item holds the body of the issue")
}

// openedTitles is the title of each pull request that the run opened. A record of the forge fake is project|item|title|body|base|parent.
func openedTitles(run foreignWriteRun) []string {
	titles := []string{}

	for _, opened := range run.rig.h.forge.opened {
		titles = append(titles, strings.Split(opened, "|")[2])
	}

	return titles
}

func TestExampleForeign_TheWriteCallsOfTheExampleAreTheOnesThatTheScenariosCover(t *testing.T) {
	t.Parallel()

	_, file := exampleRig(t, func(int) string { return "approve" })
	text, err := os.ReadFile(file) //nolint:gosec // the example copy that this test made in its own folder
	require.NoError(t, err)

	// Each call under the credential of the owner. A new writer changes a count, and the test then fails until a scenario above runs the writer with the marker.
	covered := map[string]int{"item_comment": 8, "pr_comment": 2, "item_create": 2, "pr_open": 1, "hold_item": 2}

	for call, count := range covered {
		found := regexp.MustCompile(`\b`+call+`\(`).FindAllString(string(text), -1)

		assert.Len(t, found, count, "%s is called %d times in the example: a new call needs a scenario in foreignWriteCases that gives it the marker", call, count)
	}
}

func TestExampleForeign_AResumedRunKeepsTheJudgementOfItsFirstStart(t *testing.T) {
	t.Parallel()

	const replayFlow = `def main(item):
    foreign = item_read(name = "origin").foreign
    wait(name = "ask", question = "go?")
    item_comment(name = "say", id = item.id, key = "say", text = "foreign" if foreign else "owner")
`

	h, _ := readerHarness(t)
	writer := newFakeWriter()
	origin := &originReads{fakePreflight: &fakePreflight{}, answers: []originAnswer{originOf("issue", "CONTRIBUTOR")}}
	h.writer, h.preflight, h.hosts = writer, origin, failingHosts{}

	file := writeFlow(t, replayFlow)
	interrupted(t, h, file, RunSandbox(model.SandboxOn))

	origin.mu.Lock()
	origin.answers = []originAnswer{originOf("issue", "OWNER")}
	origin.mu.Unlock()

	next := h.engine(t)
	client := h.client(t, testVersion)
	done := make(chan runOutcome, 1)

	go func() {
		result, err := next.RunFile(testItem, testProject, file, RunSandbox(model.SandboxOn))
		done <- runOutcome{result: result, err: err}
	}()

	waitOn(t, waiting[struct{}]{what: "the run to take the answer", run: runOfClient(t, client), read: func() (struct{}, bool, error) {
		return struct{}{}, client.Reply(testItem, Reply{Text: "yes"}) == nil, nil
	}})
	require.NoError(t, receive(t, done).err)

	assert.Len(t, writer.notes, 1, "the resumed run writes one comment")
	assert.Contains(t, writer.notes[0], "|foreign", "the comment keeps the judgement that the first start recorded, though the author reads as the owner now")
}

// settledForeignOrOwner runs the example to the ruling of the owner, who parks every finding, and makes the settle agent write the parked finding with the marker as its title.
func settledForeignOrOwner(t *testing.T, foreign bool) *fakeWriter {
	t.Helper()

	rig, file := exampleRig(t, func(int) string { return "changes" })
	rig.setRound("fix_rounds", oneFixRound)
	writer := newFakeWriter()
	rig.h.writer = writer

	plain := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		done := plain(request)

		if strings.Contains(request.Prompt, settleMarker) {
			text, err := json.Marshal(map[string]string{"parked": strings.ReplaceAll(parkedOne, "The retry loop never stops", foreignAgentMarker)})
			require.NoError(t, err)
			rig.put(request.OutputFile, string(text))
		}

		return done
	}

	mode := modeOff()

	if foreign {
		rig.h.preflight = &originReads{fakePreflight: &fakePreflight{}, answers: []originAnswer{originOf("issue", "CONTRIBUTOR")}}
		rig.h.hosts = failingHosts{}
		mode = RunSandbox(model.SandboxOn)
	}

	engine := rig.h.engine(t)
	in, err := pinnedInput(engine.checker, testItem, testProject, file, mode)
	require.NoError(t, err)

	in.Entry = "pipeline"
	done := make(chan runOutcome, 1)

	go func() {
		result, runErr := engine.run(in)
		done <- runOutcome{result: result, err: runErr}
	}()

	waitOn(t, ownerAsks(t, rig.h))
	require.NoError(t, rig.h.client(t, testVersion).Reply(testItem, Reply{Text: "park all"}))
	require.NoError(t, receive(t, done).err)

	return writer
}

func TestExampleForeign_AFindingThatTheOwnerParkedFilesNoIssueForAForeignItem(t *testing.T) {
	t.Parallel()

	foreign := settledForeignOrOwner(t, true)

	assert.Empty(t, foreign.created, "a foreign item files no issue for a parked finding")
	assert.Zero(t, foreignHits(foreign.notes, foreignAgentMarker), "no comment holds the text of the settle agent: %q", foreign.notes)
	assert.Positive(t, foreignHits(foreign.notes, "The review loop left 1 findings open"), "the item gets the count and the link: %q", foreign.notes)
}

func TestExampleForeign_AFindingThatTheOwnerParkedStillFilesItsIssueForAnOwnerItem(t *testing.T) {
	t.Parallel()

	owner := settledForeignOrOwner(t, false)

	assert.Len(t, owner.created, 1, "an owner item files its parked finding")
	assert.Positive(t, foreignHits(owner.created, foreignAgentMarker), "the issue of an owner item holds the title of the finding")
}
