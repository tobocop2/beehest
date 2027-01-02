package flow

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/model"
)

// lostBase is a set of trees whose remote has no branch with the name lost.
type lostBase struct {
	*fakeTrees

	lost string
}

func (l lostBase) Refresh(ctx context.Context, project, item, base string) error {
	if base == l.lost {
		return errFake
	}

	return l.fakeTrees.Refresh(ctx, project, item, base)
}

// baseFetchHarness is a harness whose project has the base branch main. The log holds the item and the base of each fetch.
func baseFetchHarness(t *testing.T) (*harness, *ensureLog) {
	t.Helper()

	h := newHarness(t)
	h.facts = func(string) model.Project { return model.Project{BaseBranch: "main"} }
	refreshed := &ensureLog{}
	h.trees.refreshed = refreshed

	return h, refreshed
}

// fetchFlow passes the result of base_fetch for the base to the command seen.
func fetchFlow(base string) string {
	return bodyFlow("r = base_fetch(base = \"" + base + "\", name = \"b\")\ncommand(name = \"seen\", run = [\"seen\", str(r.fetched)])\n")
}

func TestBaseFetch_FetchesTheBaseThatTheCallNames(t *testing.T) {
	t.Parallel()

	h, refreshed := baseFetchHarness(t)
	engine := h.engine(t)

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, fetchFlow("release")), modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{testItem + " ", testItem + " release"}, refreshed.all(), "the first step fetches the base of the item, and the call fetches the base that it names")
	assert.Equal(t, []string{"True"}, seenBy(t, h))
	assert.Contains(t, stepNames(t, engine), "base_fetch:b#1")
}

func TestBaseFetch_TheBaseOfTheItemIsNotFetchedAgain(t *testing.T) {
	t.Parallel()

	h, refreshed := baseFetchHarness(t)

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, fetchFlow("main")), modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{testItem + " "}, refreshed.all(), "only the first step of the run fetches it")
	assert.Equal(t, []string{"False"}, seenBy(t, h))
}

func TestBaseFetch_ABaseThatCannotBeFetchedEndsTheStep(t *testing.T) {
	t.Parallel()

	h, _ := baseFetchHarness(t)
	engine := launchedWith(t, h, func(deps *Deps) { deps.Trees = lostBase{fakeTrees: h.trees, lost: "release"} })

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, fetchFlow("release")), modeOff())

	require.ErrorIs(t, err, errFake)
	assert.Empty(t, h.commands.ranBy(testItem), "no step after the call reads an old base")
}

func TestBaseFetch_AWorktreeThatCannotBeMadeEndsTheStepBeforeTheFetch(t *testing.T) {
	t.Parallel()

	h, _ := baseFetchHarness(t)
	refreshed := &ensureLog{}
	h.trees = &fakeTrees{ensureErr: errFake, refreshed: refreshed}

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, fetchFlow("release")), modeOff())

	require.ErrorIs(t, err, errFake)
	require.ErrorContains(t, err, "find the folder of item "+testItem)
	assert.Equal(t, []string{testItem + " "}, refreshed.all())
}

func TestBaseFetch_ARoundItemTakesOnlyTheBaseOfItsRound(t *testing.T) {
	t.Parallel()

	h, refreshed := baseFetchHarness(t)
	s := &script{e: launchedWith(t, h, func(*Deps) {}), in: ItemInput{Item: model.RoundItem("integration/r1"), Project: testProject}}

	_, err := s.fetchBase(t.Context(), "main")
	require.ErrorContains(t, err, `reads only the base of its round. Use base = "integration/r1"`)

	done, err := s.fetchBase(t.Context(), "integration/r1")
	require.NoError(t, err)
	assert.Equal(t, baseFetchOutputs(false), done.Outputs)
	assert.Empty(t, refreshed.all())
}

func TestBaseFetch_ACallWithAnArgumentOfTheWrongTypeIsRefusedByTheBuiltin(t *testing.T) {
	t.Parallel()

	_, err := (&script{}).baseFetch(starlark.NewBuiltin(baseFetchKind, nil), nil, []starlark.Tuple{{starlark.String("base"), starlark.MakeInt(9)}})

	require.ErrorContains(t, err, "base_fetch")
}

func TestBaseFetch_AnEmptyBaseIsRefusedBeforeAnyFetch(t *testing.T) {
	t.Parallel()

	h, refreshed := baseFetchHarness(t)
	// The name comes from a result, so only the run can know that it is empty.
	flow := bodyFlow("none = command(name = \"none\", run = [\"none\"]).stdout\nbase_fetch(base = none)\n")

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, flow), modeOff())

	require.ErrorContains(t, err, "base_fetch: base must not be empty")
	assert.Equal(t, []string{testItem + " "}, refreshed.all(), "only the first step of the run fetches")
}

func TestBaseFetch_AnOpenRunThatPassedTheCallGoesOnWithNoFetch(t *testing.T) {
	t.Parallel()

	h, refreshed := baseFetchHarness(t)
	// An older file recorded the command and then the question, with no fetch before them.
	file := onThisFileRun(t, h, bodyFlow("command(name = \"first\", run = [\"first\"])\nwait(name = \"ask\", question = \"What now?\")\n"))
	acc933Write(t, file, bodyFlow("base_fetch(base = \"release\", name = \"b\")\ncommand(name = \"first\", run = [\"first\"])\nwait(name = \"ask\", question = \"What now?\")\n"))

	names := patchedAdopted(t, h, h.client(t, testVersion))

	assert.NotContains(t, names, "DBOS.patch-"+baseFetchPatch, "a run that passed the call records no marker")
	assert.NotContains(t, names, "base_fetch:b#1")
	assert.Equal(t, []string{testItem + " "}, refreshed.all())
}

func TestBaseFetch_ReplayedCallsFetchNothingAgain(t *testing.T) {
	t.Parallel()

	h, refreshed := baseFetchHarness(t)
	file := writeFlow(t, bodyFlow("base_fetch(base = \"release\", name = \"b\")\nbase_fetch(base = \"next\", name = \"b\")\nwait(name = \"ask\", question = \"go?\")\n"))
	interrupted(t, h, file)

	next := h.engine(t)
	done := runInBackground2(next, file)

	waitOn(t, ownerAsks(t, h))
	require.NoError(t, h.client(t, testVersion).Reply(testItem, Reply{Text: "yes"}))
	require.NoError(t, receive(t, done).err)

	assert.Equal(t, []string{testItem + " ", testItem + " release", testItem + " next"}, refreshed.all(), "the replay reads the recorded fetches")
	assert.Subset(t, stepNames(t, next), []string{"base_fetch:b#1", "base_fetch:b#2"})
}

func TestAgentStep_AllowPathsAcceptsAFileOfABaseThatTheRunFetched(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.commits(t, "src/release.go")
	rig.h.facts = func(string) model.Project { return model.Project{Source: rig.dir, BaseBranch: "main"} }

	var asked []string

	rig.h.trees.committed = func(bases []string, _, _ string) ([]string, error) {
		asked = bases

		return nil, nil
	}

	flow := bodyFlow("base_fetch(base = \"release\")\nbase_fetch(base = \"main\")\n" + agentCallText(`allow_paths = ["papers/**"], `))

	_, err := rig.run(t, flow, "x")

	require.NoError(t, err)
	assert.Equal(t, []string{"main", "release"}, asked)
}
