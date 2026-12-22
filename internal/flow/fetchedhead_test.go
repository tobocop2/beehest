package flow

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// readPull is an agent call with no edits that reads the commit of the expression at.
func readPull(at string) string {
	return agentCallText("inputs = {\"what\": \"the lint\"}, edits = False, at = " + at + ", ")
}

// fetchRig is an agent rig whose forge fetches the head c0ffee for a pull request of the owner.
func fetchRig(t *testing.T) *agentRig {
	t.Helper()

	rig := newAgentRig(t)
	rig.reply("", exited)
	rig.h.forge.fetchHead = "c0ffee"
	rig.h.preflight = newCodeReads(map[string]string{})

	return rig
}

func TestFetchedHead_TheAgentGetsTheHeadThatTheFetchReturned(t *testing.T) {
	t.Parallel()

	rig := fetchRig(t)

	_, err := rig.run(t, bodyFlow("f = pr_fetch(pr = 41)\n"+readPull("f.head")+readPull(`""`)), writeTo)
	require.NoError(t, err)

	seen := rig.h.agents.seen()
	require.Len(t, seen, 2)
	assert.Equal(t, "c0ffee", seen[0].At)
	assert.Empty(t, seen[1].At, "an empty at reads the head of the item")
}

func TestFetchedHead_AnyOtherCommitOrAStepThatMayEditIsRefusedBeforeTheAgent(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ body, refusal string }{
		"a commit of no fetch": {"pr_fetch(pr = 41)\n" + readPull(`"beef"`), "agent keyword at names the commit beef, which no pr_fetch of this run returned"},
		"a run with no fetch":  {readPull(`"c0ffee"`), "agent keyword at names the commit c0ffee, which no pr_fetch of this run returned"},
		"a step that may edit": {"f = pr_fetch(pr = 41)\n" + agentCallText("at = f.head, "), "agent keyword at needs edits = False"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := fetchRig(t)

			_, err := rig.run(t, bodyFlow(test.body), writeTo)

			require.ErrorContains(t, err, test.refusal)
			assert.Empty(t, rig.h.agents.seen(), "no agent starts")
		})
	}
}

func TestFetchedHead_AReplayAfterARestartReadsTheFirstHeadAndFetchesNothing(t *testing.T) {
	t.Parallel()

	rig := fetchRig(t)
	file := flowFile(t, bodyFlow("f = pr_fetch(pr = 41)\nwait(name = \"ask\", question = \"go?\")\n"+readPull("f.head")), writeTo)
	interrupted(t, rig.h, file)

	rig.h.forge.fetchHead = "beef" // the author pushed while the engine was down
	next := rig.h.engine(t)
	client := rig.h.client(t, testVersion)
	done := runInBackground2(next, file)

	waitOn(t, ownerAsks(t, rig.h))
	require.NoError(t, client.Reply(testItem, Reply{Text: "yes"}))
	require.NoError(t, receive(t, done).err)

	require.Len(t, rig.h.agents.seen(), 1)
	assert.Equal(t, "c0ffee", rig.h.agents.seen()[0].At)
	assert.Len(t, rig.h.forge.fetched, 1)
}

// silentRead is the refusal of an agent call that reads the item folder after a fetch and does not say so.
const silentRead = "Pass at = <the result of pr_fetch>.head to read the pull request, or at = \"\" to read the item folder on purpose"

func TestFetchedHead_AReadOnlyCallAfterAFetchThatDoesNotSayWhatItReadsIsRefused(t *testing.T) {
	t.Parallel()

	silent := agentCallText("inputs = {\"what\": \"the lint\"}, edits = False, ")
	rig := fetchRig(t)

	_, err := rig.run(t, bodyFlow(silent+"pr_fetch(pr = 41)\n"+silent), writeTo)

	require.ErrorContains(t, err, silentRead)
	assert.Len(t, rig.h.agents.seen(), 1, "control: the call before the fetch runs")
}

func TestFetchedHead_AStepThatMayEditNeedsNoAtAfterAFetch(t *testing.T) {
	t.Parallel()

	rig := fetchRig(t)

	_, err := rig.run(t, bodyFlow("pr_fetch(pr = 41)\n"+agentCallText("inputs = {\"what\": \"the lint\"}, ")), writeTo)

	require.NoError(t, err)
	assert.Len(t, rig.h.agents.seen(), 1)
}

func TestFetchedHead_TheDryRunRefusesAReadOnlyCallThatDoesNotSayWhatItReads(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ at, refusal string }{
		"no at":            {"", silentRead},
		"the fetched head": {"at = f.head, ", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			body := bodyFlow("f = pr_fetch(pr = 1)\nagent(name = \"a\", model = \"m\", prompt = \"p.md\", " + test.at + "edits = False)")
			err := DryRun(t.Context(), flowModules(), dryFileWithPrompt(t, body), "12", map[string]string{}, &out)

			if test.refusal == "" {
				require.NoError(t, err, out.String())

				return
			}

			require.ErrorContains(t, err, test.refusal)
		})
	}
}

// The reviews and the design step of the library judge the work of the item, so a workflow that fetched a pull request can still call it.
func TestFetchedHead_TheReviewLoopOfTheLibraryReadsTheItemFolderAfterAFetch(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, func(int) string { return "changes" }, noFindings, fileOfReview, `{"decision":"replace","reason":"unused"}`)
	rig.h.writer = newFakeWriter()
	rig.h.preflight = newCodeReads(map[string]string{})
	rig.h.forge.fetchHead = "c0ffee"
	rig.dependencies = dependencyFor("golang.org/x/net", 1)
	loop := strings.Replace(libraryLoop(rig.head, `, design_prompt = "prompts/design.md"`), "    review_fix(item", "    pr_fetch(pr = 41)\n    review_fix(item", 1)
	require.NoError(t, os.WriteFile(file, []byte(loop), 0o600))

	_, err := rig.h.engine(t).RunFile(testItem, testProject, file, modeOff())

	require.NoError(t, err)
	assert.Equal(t, 1, designSteps(rig))
	assert.Greater(t, len(rig.h.agents.seen()), 1, "a review runs before the design step")

	for _, request := range rig.h.agents.seen() {
		assert.Empty(t, request.At, request.Call)
	}
}

func TestFetchedHead_TheNoteOfAHandOffReadsWhatTheCappedStepRead(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ extra, at string }{
		"the pull request": {", edits = False, at = f.head", "c0ffee"},
		"the item folder":  {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := fetchRig(t)
			rig.script(handoffScript{ends: map[string]agent.Outcome{"agent:a": agent.OutcomeContextCap}, note: "the note"})

			_, err := rig.runHandoff(t, handoffFlow("f = pr_fetch(pr = 41)\n"+handoffCall("a", test.extra)))
			require.NoError(t, err)

			seen := rig.h.agents.seen()
			require.Len(t, seen, 3, "the capped step, the note and the replacement")

			for _, request := range seen {
				assert.Equal(t, test.at, request.At, request.Call)
			}
		})
	}
}
