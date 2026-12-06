package flow

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	forgepkg "github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// resolveFlow resolves the thread t1 and passes the number, resolved, changed and the error of the result to the command seen. The error is between brackets, so an empty one is visible.
const resolveFlow = `def main(item):
    r = pr_thread_resolve(thread = "t1", failure = "return", name = "tr")
    command(name = "seen", run = ["seen", str(r.number), str(r.resolved), str(r.changed), "[" + r.error + "]"])
`

func TestPRThreadResolve_AnOpenThreadGivesChangedTrue(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.resolveNumber, f.resolveChanged = 7, true

	_, err := walkText(t, h, resolveFlow)

	require.NoError(t, err)
	assert.Equal(t, []string{"7", "True", "True", "[]"}, seenBy(t, h))
	assert.Equal(t, []string{testProject + "|" + testItem + "|0|t1"}, f.resolved, "the call names the thread, and pr 0 stands for the pull request of the item")
}

func TestPRThreadResolve_AResolvedThreadGivesChangedFalseAndWritesNothing(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.resolveNumber, f.resolveChanged = 7, false

	_, err := walkText(t, h, resolveFlow)

	require.NoError(t, err)
	assert.Equal(t, []string{"7", "True", "False", "[]"}, seenBy(t, h), "the thread is resolved after the call, and this call wrote nothing")
}

func TestPRThreadResolve_ThePullRequestKeywordNamesThePullRequest(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.resolveNumber = 9

	_, err := walkText(t, h, "def main(item):\n    pr_thread_resolve(thread = \"t1\", pr = 9, name = \"tr\")\n")

	require.NoError(t, err)
	assert.Equal(t, []string{testProject + "|" + testItem + "|9|t1"}, f.resolved)
}

func TestPRThreadResolve_ABadCallIsRefusedBeforeAnyWrite(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ call, want string }{
		{`pr_thread_resolve(thread = "")`, "thread"},
		{`pr_thread_resolve()`, "thread"},
		{`pr_thread_resolve(thread = "t1", pr = -2)`, "pr is -2"},
		{`pr_thread_resolve(thread = "t1", failure = "no")`, "failure"},
	} {
		h, f := prHarness(t)

		_, err := walkText(t, h, "def main(item):\n    "+tt.call+"\n")

		require.Error(t, err, tt.call)
		assert.Contains(t, err.Error(), tt.want, tt.call)
		assert.Empty(t, f.resolved, "%s: a refused call writes nothing", tt.call)
	}
}

func TestPRThreadResolve_AForgeWithNoResolverIsRefusedWithNoCapability(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.resolveErr = fmt.Errorf("the forge cannot do resolving review threads: %w", forgepkg.ErrNoCapability)
	// The forge of cmd/beehest gives this error when the forge has no ThreadResolver.

	_, err := walkText(t, h, "def main(item):\n    pr_thread_resolve(thread = \"t1\", name = \"tr\")\n")

	require.ErrorIs(t, err, forgepkg.ErrNoCapability)
}

func TestPRThreadResolve_AFailedResolveStopsTheStep(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.resolveErr = errFake

	_, err := walkText(t, h, "def main(item):\n    pr_thread_resolve(thread = \"t1\", name = \"tr\")\n    command(name = \"after\", run = [\"after\"])\n")

	require.ErrorIs(t, err, errFake)
	assert.Empty(t, h.commands.ranBy(testItem), "no step after the failed write runs")
}

func TestPRThreadResolve_FailureReturnKeepsTheRedactedCauseInTheErrorField(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.resolveErr = errors.New("refused:SECRET-VALUE")

	_, err := h.engineWith(t, func(e *Engine) {
		e.redact = func(text string) string { return strings.ReplaceAll(text, "SECRET-VALUE", "REDACTED") }
	}).RunFile(testItem, testProject, writeFlow(t, resolveFlow), modeOff())

	require.NoError(t, err, "the run goes on")
	assert.Equal(t, []string{"0", "False", "False", "[refused:REDACTED]"}, seenBy(t, h), "the number is 0, and the cause is the text that the redactor returned")
}

func TestPRThreadResolve_ARunWithNoTrustedClaimWritesNothing(t *testing.T) {
	t.Parallel()

	for _, w := range stepWrites() {
		if w.name != "pr_thread_resolve" {
			continue
		}

		written, err := writeAfter(t, w, true)

		require.ErrorIs(t, err, errClaimLost)
		assert.Empty(t, written, "the claim was lost before the write, so the forge got no call")
	}
}

func TestPRThreadResolve_AReplayReturnsTheFirstAnswerAndResolvesOnce(t *testing.T) {
	t.Parallel()

	file := writeFlow(t, "def main(item):\n    r = pr_thread_resolve(thread = \"t1\", name = \"tr\")\n    wait(name = \"ask\", question = \"go?\")\n    command(name = \"seen\", run = [\"seen\", str(r.changed)])\n")
	h, f := prHarness(t)
	f.resolveNumber, f.resolveChanged = 7, true
	interrupted(t, h, file)

	next := h.engine(t)
	done := runInBackground2(next, file)

	waitOn(t, ownerAsks(t, h))
	require.NoError(t, h.client(t, testVersion).Reply(testItem, Reply{Text: "yes"}))
	require.NoError(t, receive(t, done).err)

	assert.Equal(t, []string{"True"}, seenBy(t, h), "the first answer comes back: this call changed the thread")
	assert.Len(t, f.resolved, 1, "the replay writes no second time")
}

func TestPRThreadResolve_AReplayAfterACrashBeforeTheRecordReadsResolvedAndChangedFalse(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.resolveNumber, f.resolveChanged = 7, true
	deps := h.deps()
	deps.Forge = &crashForge{forge: f, crash: newCrash(t, h), on: "resolve"}

	crashAndResume(t, h, deps, "r = pr_thread_resolve(thread = \"t1\", name = \"tr\")\ncommand(name = \"seen\", run = [\"seen\", str(r.resolved), str(r.changed)])\n")

	assert.Equal(t, []string{"True", "False"}, seenBy(t, h), "the thread is resolved, and the write that the crash cut off is not this call's")
	assert.Len(t, f.resolved, 2, "the rerun reached the forge again")
}

func TestExamplesReach_TheLibraryThreadsUsesBothBuiltins(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.resolveChanged = true
	f.feedback = PullFeedback{Number: 7, Threads: []model.Thread{
		{ID: "t1", Comments: []model.ThreadNote{{Author: "alice"}}},
		{ID: "t2", Comments: []model.ThreadNote{{Author: "alice"}}},
		{ID: "t3", Comments: []model.ThreadNote{{Author: "carol"}}},
	}}

	flow := "load(\"@beehest//threads.star\", \"resolve_answered\")\n\ndef main(item):\n    done = resolve_answered(name = \"ra\", answered = [\"t1\", \"t3\", \"t9\"], authors = [\"alice\"])\n    command(name = \"seen\", run = [\"seen\"] + done)\n"

	_, err := walkText(t, h, flow)

	require.NoError(t, err)
	assert.Equal(t, []string{"t1"}, seenBy(t, h), "only a thread that the read gave and that the list names is resolved: t3 is carol's, and t9 is no thread")
	assert.Equal(t, []string{testProject + "|" + testItem + "|7|t1"}, f.resolved, "the resolve names the pull request that the read found")
}
