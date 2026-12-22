package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// prFetchFlow is a workflow file whose main passes the head that the call `call` returns to the command seen.
func prFetchFlow(call string) string {
	return "def main(item):\n    command(name = \"seen\", at = \"\", run = [\"seen\", " + call + ".head])\n"
}

// fetchHarness is a harness whose forge says that the owner wrote every pull request.
func fetchHarness(t *testing.T) *harness {
	t.Helper()

	h := newHarness(t)
	h.preflight = &fakePreflight{}

	return h
}

func TestPRFetch_FetchesTheHeadOfTheNumberItNamesAndRecordsTheStep(t *testing.T) {
	t.Parallel()

	h := fetchHarness(t)
	h.forge.fetchHead = "c0ffee"
	engine := h.engine(t)

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, prFetchFlow(`pr_fetch(pr = 41, name = "f")`)), modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{"c0ffee"}, seenBy(t, h), "the result holds the head that the engine fetched")
	assert.Equal(t, []string{testProject + "|" + testItem + "|41"}, h.forge.fetched, "the engine fetches the number it names, once, for the item of the run")
	assert.Contains(t, stepNames(t, engine), "pr_fetch:f#1")
}

func TestPRFetch_MakesTheWorktreeOfTheItemBeforeTheFetch(t *testing.T) {
	t.Parallel()

	h := fetchHarness(t)
	made := &ensureLog{}
	h.trees = &fakeTrees{dir: t.TempDir(), ensured: made}

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, prFetchFlow(`pr_fetch(pr = 41)`)), modeOff())

	require.NoError(t, err)
	assert.Contains(t, made.all(), testItem, "the head is checked out in the worktree, so the call makes it first")
}

func TestPRFetch_TheNumberOneIsTheLowestNumberThatIsFetched(t *testing.T) {
	t.Parallel()

	h := fetchHarness(t)
	h.forge.fetchHead = "c0ffee"

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, prFetchFlow(`pr_fetch(pr = 1)`)), modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{testProject + "|" + testItem + "|1"}, h.forge.fetched, "pull request 1 exists, so the call fetches it")
}

func TestPRFetch_ANumberBelowOneIsRefusedBeforeAnyFetch(t *testing.T) {
	t.Parallel()

	h := fetchHarness(t)

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, prFetchFlow(`pr_fetch(pr = 0)`)), modeOff())

	require.ErrorContains(t, err, "`pr` is 0")
	assert.Empty(t, h.forge.fetched)
}

func TestPRFetch_ANumberThatIsNotAnIntegerIsRefusedBeforeAnyFetch(t *testing.T) {
	t.Parallel()

	h := fetchHarness(t)

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, "def main(item):\n    number = \"41\"\n    pr_fetch(pr = number)\n"), modeOff())

	require.ErrorContains(t, err, `pr_fetch: for parameter "pr": got string, want int`)
	assert.Empty(t, h.forge.fetched)
}

func TestPRFetch_AFetchThatFailsEndsTheStepWithAnErrorAndRunsNoCommand(t *testing.T) {
	t.Parallel()

	h := fetchHarness(t)
	h.forge.fetchErr = errFake

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, prFetchFlow(`pr_fetch(pr = 41)`)), modeOff())

	require.ErrorIs(t, err, errFake)
	require.ErrorContains(t, err, "fetch the head of pull request 41")
	assert.Empty(t, h.commands.ranBy(testItem), "the run ends at the fetch")
}

func TestPRFetch_AWorktreeThatCannotBeMadeEndsTheStepBeforeTheFetch(t *testing.T) {
	t.Parallel()

	h := fetchHarness(t)
	h.trees = &fakeTrees{ensureErr: errFake}

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, prFetchFlow(`pr_fetch(pr = 41)`)), modeOff())

	require.ErrorIs(t, err, errFake)
	assert.Empty(t, h.forge.fetched)
}
