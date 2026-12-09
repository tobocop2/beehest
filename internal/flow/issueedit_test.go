package flow

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"
)

// issueEditFlow changes the labels and the milestone, and passes the number, changed, the labels, the milestone, the labels written, the labels removed, the old milestone and the error to the command seen.
// Each field is between brackets, so an empty one is visible.
const issueEditFlow = `def main(item):
    r = issue_edit(add = ["bug"], remove = ["wip"], milestone = "v1", failure = "return", name = "ie")
    command(name = "seen", run = ["seen", str(r.number), str(r.changed), "[" + ",".join(r.labels) + "]", "[" + r.milestone + "]", "[" + ",".join(r.added) + "]", "[" + ",".join(r.removed) + "]", "[" + r.old_milestone + "]", "[" + r.error + "]"])
`

func TestIssueEdit_LabelsAndAMilestoneAreWrittenOnThePullRequestOfTheItem(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.tagNumber, f.tagLabels, f.tagMilestone = 7, []string{"wip"}, "v0"

	_, err := walkText(t, h, issueEditFlow)

	require.NoError(t, err)
	assert.Equal(t, []string{"7", "True", "[bug]", "[v1]", "[bug]", "[wip]", "[v0]", "[]"}, seenBy(t, h), "the result holds the state after the call and what the call replaced")
	assert.Equal(t, []string{"add|bug", "remove|wip", "milestone|v1"}, f.tagWrites, "the labels are added, then removed, then the milestone is set")
	assert.Equal(t, []TagRequest{{Add: []string{"bug"}, Remove: []string{"wip"}, Milestone: "v1"}}, f.tagAsked)
}

func TestIssueEdit_ALabelThatIsOnTheIssueAlreadyWritesNothingAndGivesChangedFalse(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.tagNumber, f.tagLabels, f.tagMilestone = 7, []string{"bug"}, "v1"

	_, err := walkText(t, h, issueEditFlow)

	require.NoError(t, err)
	assert.Equal(t, []string{"7", "False", "[bug]", "[v1]", "[]", "[]", "[]", "[]"}, seenBy(t, h), "nothing was written, so nothing is in added, removed or old_milestone")
	assert.Empty(t, f.tagWrites)
}

func TestIssueEdit_AReplayAfterACrashBeforeTheRecordReadsTheNewStateAndGivesChangedFalse(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.tagNumber = 7
	deps := h.deps()
	deps.Forge = &crashForge{forge: f, crash: newCrash(t, h), on: "tag"}

	crashAndResume(t, h, deps, "r = issue_edit(add = [\"bug\"], name = \"ie\")\ncommand(name = \"seen\", run = [\"seen\", str(r.changed), \"[\" + \",\".join(r.added) + \"]\", \",\".join(r.labels)])\n")

	assert.Equal(t, []string{"False", "[]", "bug"}, seenBy(t, h), "the forge has the label, and the write that the crash cut off is not this call's")
	assert.Equal(t, []string{"add|bug"}, f.tagWrites, "the rerun reached the forge again and wrote nothing")
	assert.Len(t, f.tagAsked, 2)
}

func TestIssueEdit_AReplayReturnsTheFirstAnswerAndWritesOnce(t *testing.T) {
	t.Parallel()

	file := writeFlow(t, "def main(item):\n    r = issue_edit(add = [\"bug\"], name = \"ie\")\n    wait(name = \"ask\", question = \"go?\")\n    command(name = \"seen\", run = [\"seen\", str(r.changed), \",\".join(r.added)])\n")
	h, f := prHarness(t)
	f.tagNumber = 7
	interrupted(t, h, file)

	next := h.engine(t)
	done := runInBackground2(next, file)

	waitOn(t, ownerAsks(t, h))
	require.NoError(t, h.client(t, testVersion).Reply(testItem, Reply{Text: "yes"}))
	require.NoError(t, receive(t, done).err)

	assert.Equal(t, []string{"True", "bug"}, seenBy(t, h), "the first answer comes back")
	assert.Len(t, f.tagAsked, 1, "the replay does not reach the forge")
	assert.Len(t, f.tagWrites, 1)
}

func TestIssueEdit_ARunWithNoTrustedClaimWritesNothing(t *testing.T) {
	t.Parallel()

	found := false

	for _, w := range stepWrites() {
		if w.name != "issue_edit" {
			continue
		}

		found = true
		written, err := writeAfter(t, w, true)

		require.ErrorIs(t, err, errClaimLost)
		assert.Empty(t, written, "the claim was lost before the write, so the forge got no write")
	}

	assert.True(t, found, "the table of step writes holds issue_edit")
}

func TestIssueEdit_ABadCallIsRefusedBeforeAnyRead(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ call, want string }{
		{`issue_edit()`, "issue_edit: give add, remove, milestone or copy_from"},
		{`issue_edit(number = 4)`, "issue_edit: give add, remove, milestone or copy_from"},
		{`issue_edit(add = [""])`, "add holds an empty label"},
		{`issue_edit(remove = [""])`, "remove holds an empty label"},
		{`issue_edit(add = ["Bug"], remove = ["bug"])`, `label "Bug" is in add and in remove`},
		{`issue_edit(add = ["a"], number = -2)`, "number is -2"},
		{`issue_edit(copy_from = -1)`, "copy_from is -1"},
		{`issue_edit(add = ["a"], failure = "no")`, "failure"},
		{`issue_edit(add = ["a"], base = "x")`, "base"},
		{`issue_edit(add = "bug")`, "add"},
		{`issue_edit(milestone = 5)`, "milestone"},
	} {
		h, f := prHarness(t)

		_, err := walkText(t, h, "def main(item):\n    "+tt.call+"\n")

		require.Error(t, err, tt.call)
		assert.Contains(t, err.Error(), tt.want, tt.call)
		assert.Empty(t, f.tagAsked, "%s: a refused call reaches no forge", tt.call)
	}
}

func TestIssueEdit_FailureReturnKeepsTheRedactedCauseAndFailureRaiseEndsTheRun(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.tagErr = errors.New("refused:SECRET-VALUE")

	_, err := h.engineWith(t, func(e *Engine) {
		e.redact = func(text string) string { return strings.ReplaceAll(text, "SECRET-VALUE", "REDACTED") }
	}).RunFile(testItem, testProject, writeFlow(t, issueEditFlow), modeOff())

	require.NoError(t, err, "the run goes on")
	assert.Equal(t, []string{"0", "False", "[]", "[]", "[]", "[]", "[]", "[refused:REDACTED]"}, seenBy(t, h), "the number is 0, no list has a name, and the cause is the text that the redactor returned")

	h, f = prHarness(t)
	f.tagErr = errors.New("refused")

	_, err = walkText(t, h, "def main(item):\n    issue_edit(add = [\"bug\"], name = \"ie\")\n    command(name = \"after\", run = [\"after\"])\n")

	require.ErrorContains(t, err, "refused", "failure raise ends the run")
	assert.Empty(t, h.commands.ranBy(testItem), "no step after the refusal runs")
}

func TestIssueEdit_ForbidTextRefusesALabelOrAMilestoneBeforeAnyRead(t *testing.T) {
	t.Parallel()

	for _, call := range []string{
		`issue_edit(add = ["the secret label"], forbid_text = ["secret"], name = "n")`,
		`issue_edit(milestone = "a secret milestone", forbid_text = ["secret"], name = "n")`,
	} {
		h, f := prHarness(t)

		_, err := walkText(t, h, "def main(item):\n    "+call+"\n")

		require.Error(t, err, call)
		assert.Contains(t, err.Error(), "forbid_text", call)
		assert.Empty(t, f.tagAsked, "%s: the text is refused before any read or write", call)
	}

	h, f := prHarness(t)

	_, err := walkText(t, h, "def main(item):\n    issue_edit(add = [\"clean\"], remove = [\"secret\"], forbid_text = [\"secret\"], name = \"n\")\n")

	require.NoError(t, err)
	assert.Equal(t, []TagRequest{{Add: []string{"clean"}, Remove: []string{"secret"}}}, f.tagAsked, "a label to remove writes no text, and a label that no pattern matches is written")
}

func TestIssueEdit_AWriteThatFailsAfterAnEarlierWriteNamesTheEarlierWrite(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.tagNumber, f.tagLateErr = 7, errors.New("remove:refused")

	_, err := walkText(t, h, issueEditFlow)

	require.NoError(t, err, "failure return keeps the run going")
	assert.Equal(t, []string{"7", "True", "[bug]", "[]", "[bug]", "[]", "[]", "[remove:refused]"}, seenBy(t, h), "the labels went through, so the result holds them next to the error")

	h, f = prHarness(t)
	f.tagNumber, f.tagLateErr = 7, errors.New("remove:refused")

	_, err = walkText(t, h, "def main(item):\n    issue_edit(add = [\"bug\"], remove = [\"wip\"], name = \"ie\")\n")

	require.ErrorContains(t, err, "remove:refused")
	require.ErrorContains(t, err, `added "bug"`, "a failed step records no result, so the error names the write that went through")
}

func TestIssueEdit_ANumberOfAnIssueIsWrittenWithNoLookupOfAPullRequest(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.tagNumber = 40

	_, err := walkText(t, h, "def main(item):\n    issue_edit(number = 40, add = [\"bug\"], copy_from = 12, name = \"ie\")\n")

	require.NoError(t, err)
	assert.Equal(t, []TagRequest{{Number: 40, CopyFrom: 12, Add: []string{"bug"}}}, f.tagAsked, "the number and the source reach the forge as the call gave them")
}

func TestDryRun_IssueEditWritesNothing(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	body := "def main(item):\n    r = issue_edit(name = \"lb\", add = [\"bug\"], milestone = \"v1\")\n    if not r.changed or r.number != 1 or r.milestone != \"v1\" or r.added != [\"bug\"]:\n        fail(\"the dry run did not show the edit on the dry-run pull request\")\n    command(run = [\"seen\"], name = \"seen\")\n"
	require.NoError(t, DryRun(t.Context(), flowModules(), dryFile(t, body), "12", map[string]string{}, &out), out.String())

	assert.Contains(t, out.String(), "issue_edit:lb#1")
	assert.Contains(t, out.String(), "command:seen#1", "the run passed the check: the edit is shown as done on pull request 1")
}

func TestIssueEdit_ThePartialErrorOfAStepThatWroteNothingIsTheErrorAsItIs(t *testing.T) {
	t.Parallel()

	s := &script{e: &Engine{redact: func(text string) string { return text }}}
	cause := errors.New("cause")

	require.NoError(t, s.partialTag(TagResult{Changed: true}, nil))
	assert.Equal(t, cause, s.partialTag(TagResult{}, cause), "no write went through")
	assert.EqualError(t, s.partialTag(TagResult{Changed: true, Removed: []string{"a"}}, cause), `cause (an earlier write of this call went through: removed "a")`)
}

func TestTagPull_ThePullLibraryTagsThePullRequestAndKeepsTheRunGoingOnARefusal(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.tagNumber, f.tagLabels = 7, []string{"wip"}

	flow := "load(\"@beehest//pull.star\", \"tag_pull\")\n\ndef main(item):\n    r = tag_pull(name = \"tp\", number = 7, add = [\"bug\"], remove = [\"wip\"], milestone = \"v1\", copy_from = 3, forbid_text = [\"secret\"])\n    command(name = \"seen\", run = [\"seen\", str(r.changed), \",\".join(r.labels), r.milestone])\n"

	_, err := walkText(t, h, flow)

	require.NoError(t, err)
	assert.Equal(t, []string{"True", "bug", "v1"}, seenBy(t, h))
	assert.Equal(t, []TagRequest{{Number: 7, CopyFrom: 3, Add: []string{"bug"}, Remove: []string{"wip"}, Milestone: "v1"}}, f.tagAsked, "every argument of the library function reaches the builtin")

	h, f = prHarness(t)
	f.tagErr = errors.New("refused")

	refused := "load(\"@beehest//pull.star\", \"tag_pull\")\n\ndef main(item):\n    r = tag_pull(name = \"tp\", add = [\"bug\"])\n    command(name = \"seen\", run = [\"seen\", str(r.changed), r.error])\n"

	_, err = walkText(t, h, refused)

	require.NoError(t, err, "a refused tag returns, and the run goes on")
	assert.Equal(t, []string{"False", "refused"}, seenBy(t, h), "the command after the refusal ran, and the refusal is the field error of the result")

	h, _ = prHarness(t)

	_, err = walkText(t, h, "load(\"@beehest//pull.star\", \"tag_pull\")\n\ndef main(item):\n    tag_pull(name = \"tp\", add = [\"a secret label\"], forbid_text = [\"secret\"])\n")

	require.ErrorContains(t, err, "forbid_text", "the pattern reaches the builtin")
}

func TestDryRun_TagPullShowsTheTagOnTheDryRunPullRequestAndWritesNothing(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	body := "load(\"@beehest//pull.star\", \"tag_pull\")\n\ndef main(item):\n    r = tag_pull(name = \"tp\", add = [\"bug\"], remove = [\"wip\"], milestone = \"v1\")\n    if not r.changed or r.number != 1 or r.labels != [\"bug\"] or r.added != [\"bug\"] or r.removed != [\"wip\"] or r.milestone != \"v1\":\n        fail(\"the dry run did not show the tag on the dry-run pull request\")\n    command(run = [\"seen\"], name = \"seen\")\n"
	require.NoError(t, DryRun(t.Context(), flowModules(), dryFile(t, body), "12", map[string]string{}, &out), out.String())

	assert.Contains(t, out.String(), "issue_edit:tp#1")
	assert.Contains(t, out.String(), "command:seen#1")
}

func TestIssueEdit_TheArgumentsOfACallThatTheCheckLetThroughAreRefusedWhenTheRunReadsThem(t *testing.T) {
	t.Parallel()

	word := func(name string, value starlark.Value) starlark.Tuple {
		return starlark.Tuple{starlark.String(name), value}
	}
	bug, listed := starlark.String("bug"), starlark.NewList([]starlark.Value{starlark.String("bug")})

	for _, tt := range []struct {
		name   string
		kwargs []starlark.Tuple
		want   string
	}{
		{"an unknown keyword", []starlark.Tuple{word("base", bug)}, "base"},
		{"an add that is no list", []starlark.Tuple{word("add", bug)}, "add"},
		{"a remove that is no list", []starlark.Tuple{word("add", listed), word("remove", bug)}, "remove"},
		{"a call that changes nothing", []starlark.Tuple{word("number", starlark.MakeInt(4))}, "give add, remove, milestone or copy_from"},
	} {
		_, err := tagArguments(starlark.NewBuiltin("issue_edit", nil), nil, tt.kwargs)

		require.Error(t, err, tt.name)
		assert.Contains(t, err.Error(), tt.want, tt.name)
	}

	call, err := tagArguments(starlark.NewBuiltin("issue_edit", nil), nil, []starlark.Tuple{word("add", listed)})

	require.NoError(t, err)
	assert.Equal(t, []string{"bug"}, call.req.Add)
}
