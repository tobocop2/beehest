package flow

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// prEditFlow edits the title and the body, and passes the number, changed, the new text and the old text to the command seen. Each text is between brackets, so an empty one is visible.
const prEditFlow = `def main(item):
    r = pr_edit(title = "new-title", body = "new-body", failure = "return", name = "ed")
    command(name = "seen", run = ["seen", str(r.number), str(r.changed), "[" + r.title + "]", "[" + r.body + "]", "[" + r.old_title + "]", "[" + r.old_body + "]", "[" + r.error + "]"])
`

func TestPREdit_ABodyAndATitleAreWrittenOnThePullRequestOfTheItem(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.editNumber, f.pullTitle, f.pullBody = 7, "old-title", "old-body"

	_, err := walkText(t, h, prEditFlow)

	require.NoError(t, err)
	assert.Equal(t, []string{"7", "True", "[new-title]", "[new-body]", "[old-title]", "[old-body]", "[]"}, seenBy(t, h), "the result holds the text after the call and the text that the call replaced")
	assert.Equal(t, []string{"body|new-body", "title|new-title"}, f.editWrites, "the body is written first, then the title")
	assert.Equal(t, []EditRequest{{Title: "new-title", Body: "new-body"}}, f.editAsked)
}

func TestPREdit_TheTextThatIsOnThePullRequestAlreadyWritesNothingAndGivesChangedFalse(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.editNumber, f.pullTitle, f.pullBody = 7, "new-title", "new-body"

	_, err := walkText(t, h, prEditFlow)

	require.NoError(t, err)
	assert.Equal(t, []string{"7", "False", "[new-title]", "[new-body]", "[]", "[]", "[]"}, seenBy(t, h), "nothing was replaced, so no old text is recorded")
	assert.Empty(t, f.editWrites)
}

func TestPREdit_AReplayAfterACrashBeforeTheRecordReadsTheNewTextAndWritesOnce(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.editNumber, f.pullBody = 7, "old-body"
	deps := h.deps()
	deps.Forge = &crashForge{forge: f, crash: newCrash(t, h), on: "edit"}

	crashAndResume(t, h, deps, "r = pr_edit(body = \"new-body\", name = \"ed\")\ncommand(name = \"seen\", run = [\"seen\", str(r.changed), \"[\" + r.old_body + \"]\", r.body])\n")

	assert.Equal(t, []string{"False", "[]", "new-body"}, seenBy(t, h), "the forge has the new text, and the write that the crash cut off is not this call's")
	assert.Equal(t, []string{"body|new-body"}, f.editWrites, "the rerun reached the forge again and wrote nothing")
	assert.Len(t, f.editAsked, 2)
}

func TestPREdit_AReplayReturnsTheFirstAnswerAndWritesOnce(t *testing.T) {
	t.Parallel()

	file := writeFlow(t, "def main(item):\n    r = pr_edit(body = \"new-body\", name = \"ed\")\n    wait(name = \"ask\", question = \"go?\")\n    command(name = \"seen\", run = [\"seen\", str(r.changed), \"[\" + r.old_body + \"]\"])\n")
	h, f := prHarness(t)
	f.editNumber, f.pullBody = 7, "old-body"
	interrupted(t, h, file)

	next := h.engine(t)
	done := runInBackground2(next, file)

	waitOn(t, ownerAsks(t, h))
	require.NoError(t, h.client(t, testVersion).Reply(testItem, Reply{Text: "yes"}))
	require.NoError(t, receive(t, done).err)

	assert.Equal(t, []string{"True", "[old-body]"}, seenBy(t, h), "the first answer comes back, with the old text of the first call")
	assert.Len(t, f.editAsked, 1, "the replay does not reach the forge")
	assert.Len(t, f.editWrites, 1)
}

func TestPREdit_ATextThatChangedSinceTheRunReadItIsRefusedAndWritesNothing(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.editNumber, f.pullBody = 7, "edited-by-a-person"

	_, err := walkText(t, h, "def main(item):\n    pr_edit(body = \"new-body\", expect_body = \"read-before\", name = \"ed\")\n    command(name = \"after\", run = [\"after\"])\n")

	require.ErrorIs(t, err, errEditMoved)
	assert.Equal(t, []EditRequest{{Body: "new-body", ExpectBody: "read-before"}}, f.editAsked, "the expected text reaches the forge")
	assert.Empty(t, f.editWrites)
	assert.Equal(t, "edited-by-a-person", f.pullBody)
	assert.Empty(t, h.commands.ranBy(testItem), "no step after the refusal runs")

	log, err := os.ReadFile(filepath.Join(h.opts.StateDir, "flow.log"))
	require.NoError(t, err)
	assert.NotContains(t, string(log), "the workflow goes on", "a step that fails does not say that the workflow goes on")

	h, f = prHarness(t)
	f.editNumber, f.pullBody = 7, "read-before"

	_, err = walkText(t, h, "def main(item):\n    pr_edit(body = \"new-body\", expect_body = \"read-before\", name = \"ed\")\n")

	require.NoError(t, err)
	assert.Equal(t, []string{"body|new-body"}, f.editWrites, "a text that is the expected text is written")
}

func TestPREdit_AnEditThatFailsAndLetsTheRunGoOnIsInTheLogOnceWithItsCause(t *testing.T) {
	t.Parallel()

	file := writeFlow(t, "def main(item):\n    r = pr_edit(body = \"new-body\", expect_body = \"read-before\", failure = \"return\", name = \"ed\")\n    wait(name = \"ask\", question = \"go?\")\n    command(name = \"seen\", run = [\"seen\", str(r.body == \"edited-by-a-person\\n\")])\n")
	h, f := prHarness(t)
	f.editNumber, f.pullBody = 7, "edited-by-a-person\n"
	interrupted(t, h, file)

	next := h.engine(t)
	done := runInBackground2(next, file)

	waitOn(t, ownerAsks(t, h))
	require.NoError(t, h.client(t, testVersion).Reply(testItem, Reply{Text: "yes"}))
	require.NoError(t, receive(t, done).err)

	log, err := os.ReadFile(filepath.Join(h.opts.StateDir, "flow.log"))
	require.NoError(t, err)

	refusal := regexp.MustCompile(`level=WARN msg="the edit of the pull request was refused or failed; the workflow goes on" item=` + testItem + ` step=\S*ed\S* error="` + errEditMoved.Error())
	assert.Len(t, refusal.FindAll(log, -1), 1, "the replay does not repeat the line")
	assert.Equal(t, []string{"True"}, seenBy(t, h), "a recorded text with a line break at its end comes back as it is")
	assert.Len(t, f.editAsked, 1, "the replay does not reach the forge")
}

func TestPREdit_ARunWithNoTrustedClaimWritesNothing(t *testing.T) {
	t.Parallel()

	found := false

	for _, w := range stepWrites() {
		if w.name != "pr_edit" {
			continue
		}

		found = true
		written, err := writeAfter(t, w, true)

		require.ErrorIs(t, err, errClaimLost)
		assert.Empty(t, written, "the claim was lost before the write, so the forge got no write")
	}

	assert.True(t, found, "the table of step writes holds pr_edit")
}

func TestPREdit_ABadCallIsRefusedBeforeAnyWrite(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ call, want string }{
		{`pr_edit()`, "pr_edit: give title, body or both"},
		{`pr_edit(name = "n")`, "pr_edit: give title, body or both"},
		{`pr_edit(title = "t", expect_body = "b")`, "pr_edit: expect_body needs body"},
		{`pr_edit(body = "b", expect_title = "t")`, "pr_edit: expect_title needs title"},
		{`pr_edit(body = "b", failure = "no")`, "failure"},
		{`pr_edit(body = "b", base = "x")`, "base"},
	} {
		h, f := prHarness(t)

		_, err := walkText(t, h, "def main(item):\n    "+tt.call+"\n")

		require.Error(t, err, tt.call)
		assert.Contains(t, err.Error(), tt.want, tt.call)
		assert.Empty(t, f.editAsked, "%s: a refused call reaches no forge", tt.call)
	}
}

func TestPREdit_FailureReturnKeepsTheRedactedCauseInTheErrorField(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.editErr = errors.New("refused:SECRET-VALUE")

	_, err := h.engineWith(t, func(e *Engine) {
		e.redact = func(text string) string { return strings.ReplaceAll(text, "SECRET-VALUE", "REDACTED") }
	}).RunFile(testItem, testProject, writeFlow(t, prEditFlow), modeOff())

	require.NoError(t, err, "the run goes on")
	assert.Equal(t, []string{"0", "False", "[]", "[]", "[]", "[]", "[refused:REDACTED]"}, seenBy(t, h), "the number is 0, no text is shown, and the cause is the text that the redactor returned")
}

func TestPREdit_FailureReturnShowsTheTextsThatStandWhenTheTextMoved(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.editNumber, f.pullTitle, f.pullBody = 7, "old-title", "edited-by-a-person"

	_, err := walkText(t, h, strings.Replace(prEditFlow, `failure =`, `expect_body = "read-before", failure =`, 1))

	require.NoError(t, err)
	assert.Equal(t, []string{"7", "False", "[old-title]", "[edited-by-a-person]", "[]", "[]", "[" + errEditMoved.Error() + "]"}, strings.SplitN(strings.Join(seenBy(t, h), " "), " ", 7))
	assert.Empty(t, f.editWrites)
}

func TestPREdit_ForbidTextRefusesBeforeAnyWrite(t *testing.T) {
	t.Parallel()

	for _, call := range []string{
		`pr_edit(body = "line one\nthe secret here", forbid_text = ["secret"], name = "n")`,
		`pr_edit(title = "a secret title", forbid_text = ["secret"], name = "n")`,
	} {
		h, f := prHarness(t)

		_, err := walkText(t, h, "def main(item):\n    "+call+"\n")

		require.Error(t, err, call)
		assert.Contains(t, err.Error(), "forbid_text", call)
		assert.Empty(t, f.editAsked, "%s: the text is refused before any read or write", call)
	}

	h, f := prHarness(t)

	_, err := walkText(t, h, "def main(item):\n    pr_edit(body = \"clean text\", forbid_text = [\"secret\"], name = \"n\")\n")

	require.NoError(t, err)
	assert.Equal(t, []string{"body|clean text"}, f.editWrites, "a text that no pattern matches is written")
}

func TestPREdit_AForgeThatRefusesTheAuthorStopsTheStepAndRecordsNoOldText(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.editErr = &model.NotAuthorError{Reason: "its author is \"dev\", not the owner"}

	_, err := walkText(t, h, "def main(item):\n    pr_edit(body = \"new-body\", name = \"ed\")\n    command(name = \"after\", run = [\"after\"])\n")

	var refused *model.NotAuthorError

	require.ErrorAs(t, err, &refused)
	assert.Empty(t, h.commands.ranBy(testItem), "no step after the refusal runs")
	assert.Empty(t, f.editWrites)

	h, f = prHarness(t)
	f.editErr = &model.NotAuthorError{Reason: "its author is \"dev\", not the owner"}
	f.pullBody = "old-body"

	_, err = walkText(t, h, prEditFlow)

	require.NoError(t, err, "failure return keeps the run going")
	assert.Equal(t, []string{"0", "False", "[]", "[]", "[]", "[]"}, seenBy(t, h)[:6], "no text and no old text come back from a refused write")
}

func TestPREdit_ThePullLibraryEditsTheBodyAndKeepsTheRunGoingOnARefusal(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.editNumber, f.pullBody = 7, "old-body"

	flow := "load(\"@beehest//pull.star\", \"edit_pull\")\n\ndef main(item):\n    r = edit_pull(name = \"ep\", body = \"new-body\", expect_body = \"old-body\")\n    command(name = \"seen\", run = [\"seen\", str(r.changed), r.body, r.old_body])\n"

	_, err := walkText(t, h, flow)

	require.NoError(t, err)
	assert.Equal(t, []string{"True", "new-body", "old-body"}, seenBy(t, h))
	assert.Equal(t, []string{"body|new-body"}, f.editWrites)

	h, f = prHarness(t)
	f.editErr = errors.New("refused")

	refused := "load(\"@beehest//pull.star\", \"edit_pull\")\n\ndef main(item):\n    r = edit_pull(name = \"ep\", body = \"new-body\")\n    command(name = \"seen\", run = [\"seen\", str(r.changed), r.error])\n"

	_, err = walkText(t, h, refused)

	require.NoError(t, err, "a refused edit returns, and the run goes on")
	assert.Equal(t, []string{"False", "refused"}, seenBy(t, h), "the command after the refused edit ran, and the refusal is the field error of the result")
	assert.Empty(t, f.editWrites)
}

func TestDryRun_PREditWritesNothing(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	body := "def main(item):\n    r = pr_edit(name = \"ed\", title = \"t\", body = \"b\")\n    if not r.changed or r.number != 1 or r.title != \"t\" or r.body != \"b\":\n        fail(\"the dry run did not show the edit on the dry-run pull request\")\n    command(run = [\"seen\"], name = \"seen\")\n"
	require.NoError(t, DryRun(t.Context(), flowModules(), dryFile(t, body), "12", map[string]string{}, &out), out.String())

	assert.Contains(t, out.String(), "pr_edit:ed#1")
	assert.Contains(t, out.String(), "command:seen#1", "the run passed the check: the edit is shown as done on pull request 1")
}

func TestPREdit_ATitleThatFailsAfterTheBodyWasWrittenGivesTheBodyWriteAndTheErrorOnTheFirstCall(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.editNumber, f.pullTitle, f.pullBody = 7, "old-title", "old-body"
	f.editTitleErr = errors.New("title:refused")

	flow := "def main(item):\n    r = pr_edit(title = \"new-title\", body = \"new-body\", failure = \"return\", name = \"ed\")\n    command(name = \"seen\", run = [\"seen\", str(r.number), str(r.changed), \"[\" + r.title + \"]\", \"[\" + r.body + \"]\", \"[\" + r.old_title + \"]\", \"[\" + r.old_body + \"]\", \"[\" + r.error + \"]\"])\n"

	_, err := walkText(t, h, flow)

	require.NoError(t, err, "failure return keeps the run going")
	assert.Equal(t, []string{"7", "True", "[old-title]", "[new-body]", "[]", "[old-body]", "[title:refused]"}, seenBy(t, h), "the body went through, so the result holds it with its old text, and the error is next to it")
	assert.Equal(t, []string{"body|new-body"}, f.editWrites)
}

func TestPREdit_ATitleThatFailsAfterTheBodyWasWrittenFailsTheStepWithTheOldBodyInTheError(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.editNumber, f.pullTitle, f.pullBody = 7, "old-title", "old-body"
	f.editTitleErr = errors.New("title:refused")

	_, err := walkText(t, h, "def main(item):\n    pr_edit(title = \"new-title\", body = \"new-body\", name = \"ed\")\n")

	require.ErrorContains(t, err, "title:refused")
	require.ErrorContains(t, err, `the old body was "old-body"`, "a failed step records no result, so the error holds the text that the write replaced")
	assert.Equal(t, []string{"body|new-body"}, f.editWrites)
}

func TestPREdit_APullLibraryCallPassesTheExpectedTextAndTheForbiddenTextOn(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.editNumber, f.pullTitle, f.pullBody = 7, "old-title", "old-body"

	flow := "load(\"@beehest//pull.star\", \"edit_pull\")\n\ndef main(item):\n    edit_pull(name = \"ep\", title = \"new-title\", body = \"new-body\", expect_title = \"old-title\", expect_body = \"old-body\", forbid_text = [\"secret\"])\n"

	_, err := walkText(t, h, flow)

	require.NoError(t, err)
	assert.Equal(t, []EditRequest{{Title: "new-title", Body: "new-body", ExpectTitle: "old-title", ExpectBody: "old-body"}}, f.editAsked, "the expected text reaches the forge")

	h, f = prHarness(t)

	flow = "load(\"@beehest//pull.star\", \"edit_pull\")\n\ndef main(item):\n    edit_pull(name = \"ep\", body = \"a secret body\", forbid_text = [\"secret\"])\n"

	_, err = walkText(t, h, flow)

	require.ErrorContains(t, err, "forbid_text", "the forbidden text is refused through the library call")
	assert.Empty(t, f.editAsked)
}

func TestPREdit_AnExpectedTextOfTheCallIsAcceptedWhenThePullRequestHasTheNewTextAlready(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.editNumber, f.pullBody = 7, "new-body"

	flow := "def main(item):\n    r = pr_edit(body = \"new-body\", expect_body = \"old-body\", name = \"ed\")\n    command(name = \"seen\", run = [\"seen\", str(r.changed), \"[\" + r.old_body + \"]\", r.body])\n"

	_, err := walkText(t, h, flow)

	require.NoError(t, err, "the text of a first run that crashed after its write is the new text, and the repeat is no refusal")
	assert.Equal(t, []string{"False", "[]", "new-body"}, seenBy(t, h))
	assert.Empty(t, f.editWrites)
}

func TestPREdit_ASecretWithNewlinesAndQuotesInTheOldBodyIsRedactedBeforeItIsQuotedInTheErrorOfAFailedStep(t *testing.T) {
	t.Parallel()

	// The quoted text of the old body escapes the newline and the quote, so the raw value that the redactor knows no longer matches the quoted text.
	planted := "line-one\nline-\"two\""
	h, f := prHarness(t)
	f.editNumber, f.pullBody = 7, planted
	f.editTitleErr = errors.New("title:refused")

	_, err := h.engineWith(t, func(e *Engine) {
		e.redact = func(text string) string { return strings.ReplaceAll(text, planted, "REDACTED") }
	}).RunFile(testItem, testProject, writeFlow(t, "def main(item):\n    pr_edit(title = \"new-title\", body = \"new-body\", name = \"ed\")\n"), modeOff())

	require.ErrorContains(t, err, `the old body was "REDACTED"`, "the old body is in the error, after the redactor ran on the raw text")
	assert.NotContains(t, err.Error(), planted, "the error has no raw planted text")
	assert.NotContains(t, err.Error(), `line-one\nline-\"two\"`, "the error has no quoted planted text")
	assert.Equal(t, []string{"body|new-body"}, f.editWrites)
}

func TestPREdit_ALongOldBodyIsCutInTheErrorAndTheErrorSaysSo(t *testing.T) {
	t.Parallel()

	oldBody := strings.Repeat("b", 2000)
	h, f := prHarness(t)
	f.editNumber, f.pullTitle, f.pullBody = 7, "old-title", oldBody
	f.editTitleErr = errors.New("title:refused")

	_, err := walkText(t, h, "def main(item):\n    pr_edit(title = \"new-title\", body = \"new-body\", name = \"ed\")\n")

	require.ErrorContains(t, err, "title:refused")
	require.ErrorContains(t, err, "the old body was", "the error still names the field that was written")
	assert.Contains(t, err.Error(), "cut at 160 characters", "the error says that the quoted text was cut")
	assert.NotContains(t, err.Error(), oldBody)
	assert.Less(t, len(err.Error()), 500, "the error line does not grow with the body")

	// The secret starts at character 155, so a cut before the redactor would keep its first five characters and the redactor could not match them.
	secret := "SECRET-VALUE-XYZ"
	h, f = prHarness(t)
	f.editNumber, f.pullTitle, f.pullBody = 7, "old-title", strings.Repeat("b", 155)+secret+strings.Repeat("c", 100)
	f.editTitleErr = errors.New("title:refused")

	_, err = h.engineWith(t, func(e *Engine) {
		e.redact = func(text string) string { return strings.ReplaceAll(text, secret, "REDACTED") }
	}).RunFile(testItem, testProject, writeFlow(t, "def main(item):\n    pr_edit(title = \"new-title\", body = \"new-body\", name = \"ed\")\n"), modeOff())

	require.ErrorContains(t, err, "cut at 160 characters")
	assert.NotContains(t, err.Error(), "SECR", "the redactor reads the whole text before the cut, so no prefix of the secret is left")

	for _, short := range []string{"old-body", "Fix the thing.\n\nSteps:\n- one\n  - two  spaced\n", strings.Repeat("é", 160)} {
		h, f = prHarness(t)
		f.editNumber, f.pullTitle, f.pullBody = 7, "old-title", short
		f.editTitleErr = errors.New("title:refused")

		_, err = walkText(t, h, "def main(item):\n    pr_edit(title = \"new-title\", body = \"new-body\", name = \"ed\")\n")

		require.ErrorContains(t, err, "the old body was "+strconv.Quote(short), "a text of at most 160 characters is quoted whole, with its line breaks and spaces")
		assert.NotContains(t, err.Error(), "cut at", "a short text is not marked as cut")
	}
}

func TestSameText_ReadsALineEndingOfCRLFAsLFAndNothingElseAsEqual(t *testing.T) {
	t.Parallel()

	assert.True(t, SameText("one\r\ntwo", "one\ntwo"))
	assert.True(t, SameText("same", "same"))
	assert.True(t, SameText("one\ntwo", "one\r\ntwo"), "each side is read with CRLF as LF")
	assert.False(t, SameText("one\ntwo", "one two"), "a different text is not the same")
	assert.False(t, SameText("one\rtwo", "one\ntwo"), "a lone CR is not a line ending of CRLF")
}

func TestPREdit_TheForgeOfTheTestsReadsALineEndingOfCRLFAsLFLikeTheForgeOfTheCommands(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.editNumber, f.pullBody = 7, "one\r\ntwo"

	_, err := walkText(t, h, "def main(item):\n    pr_edit(body = \"one\\ntwo\", name = \"ed\")\n")

	require.NoError(t, err)
	assert.Empty(t, f.editWrites, "the same text with another line ending writes nothing")

	h, f = prHarness(t)
	f.editNumber, f.pullBody = 7, "read\r\nbefore"

	_, err = walkText(t, h, "def main(item):\n    pr_edit(body = \"new-body\", expect_body = \"read\\nbefore\", name = \"ed\")\n")

	require.NoError(t, err, "the expected text matches a text with another line ending")
	assert.Equal(t, []string{"body|new-body"}, f.editWrites)
}
