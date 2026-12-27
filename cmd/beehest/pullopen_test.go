package main

import (
	"context"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// openForge answers the reads of pulls.Open and records each write. The methods it does not define panic.
type openForge struct {
	forge.Forge

	open     map[string]int // branch -> number of its open pull request
	merged   map[string]int
	others   map[string][]model.PullRequest // branch -> more rows on a branch of that name, such as those of forks
	def      string
	bodies   map[int]string
	stacks   map[int]string
	created  []model.NewPull
	linked   []string
	setBody  []string
	linkMake string // the stack id that a link gives both pull requests
	// bases is the base branch of each pull request; a pull request not in it targets round-1.
	bases     map[int]string
	linkBases []string // the base that each link was given
	unstacked []int
	// A link with no base moves the base of the parent to main, as the forge does. movesFirst makes the first link do it whatever its base, and stubborn makes every link do it.
	movesFirst bool
	stubborn   bool
	keepStack  bool // the unstack leaves the stack in place, as gh does for a pull request that is queued for merge
	// fail makes the call of that key fail with errFake. A key is the method, then the argument that tells calls apart: "BranchPulls:bb-4", "StackID:20", "StackID:20:linked" (after a link).
	fail map[string]bool
}

func (f *openForge) failed(key string) error {
	if f.fail[key] {
		return errFake
	}

	return nil
}

func (f *openForge) BranchPulls(_ context.Context, branch string) ([]model.PullRequest, error) {
	if err := f.failed("BranchPulls:" + branch); err != nil {
		return nil, err
	}

	var rows []model.PullRequest

	if n, ok := f.open[branch]; ok {
		rows = append(rows, pullIn(n, "OPEN", false))
	}

	if n, ok := f.merged[branch]; ok {
		rows = append(rows, pullIn(n, "MERGED", false))
	}

	return append(rows, f.others[branch]...), nil
}

// pullIn is the pull request n in the state. Its head is in a fork or in the repository.
func pullIn(n int, state string, fork bool) model.PullRequest {
	return model.PullRequest{Number: n, State: &state, CrossRepository: &fork}
}

// openForks are count open pull requests from forks, numbered from first.
func openForks(first, count int) []model.PullRequest {
	var rows []model.PullRequest
	for n := range count {
		rows = append(rows, pullIn(first+n, "OPEN", true))
	}

	return rows
}

func (f *openForge) DefaultBranch(context.Context) (string, error) {
	return f.def, f.failed("DefaultBranch")
}

func (f *openForge) PRBody(_ context.Context, pr int) (string, error) {
	return f.bodies[pr], f.failed("PRBody")
}

func (f *openForge) SetBody(_ context.Context, pr int, body string) error {
	f.setBody = append(f.setBody, body)
	f.bodies[pr] = body

	return f.failed("SetBody")
}

func (f *openForge) SetTitle(context.Context, int, string) error { return f.failed("SetTitle") }

func (f *openForge) StackID(_ context.Context, pr int) (string, error) {
	key := "StackID:" + strconv.Itoa(pr)
	if len(f.linked) > 0 {
		key += ":linked"
	}

	if len(f.unstacked) > 0 {
		key += ":unstacked"
	}

	return f.stacks[pr], f.failed(key)
}

func (f *openForge) CreatePR(_ context.Context, req model.NewPull) (int, error) {
	if err := f.failed("CreatePR"); err != nil {
		return 0, err
	}

	f.created = append(f.created, req)
	f.open[req.Head] = 50 + len(f.created)
	f.bodies[f.open[req.Head]] = req.Body

	return f.open[req.Head], nil
}

func (f *openForge) LinkStack(_ context.Context, parent, child int, base string) error {
	first := f.stacks[parent] == ""

	f.linked = append(f.linked, strconv.Itoa(parent)+">"+strconv.Itoa(child))
	f.linkBases = append(f.linkBases, base)

	if len(f.linked) == 2 {
		if err := f.failed("LinkStack:2"); err != nil {
			return err
		}
	}

	f.stacks[parent], f.stacks[child] = f.linkMake, f.linkMake

	switch {
	case f.stubborn || (f.movesFirst && len(f.linked) == 1) || (first && base == ""):
		f.bases[parent] = "main"
	case first:
		f.bases[parent] = base
	}

	return f.failed("LinkStack")
}

func (f *openForge) Unstack(_ context.Context, pr int) error {
	f.unstacked = append(f.unstacked, pr)

	if !f.keepStack {
		f.stacks = map[int]string{}
	}

	return f.failed("Unstack")
}

func (f *openForge) SetBase(_ context.Context, pr int, base string) error {
	f.bases[pr] = base

	return f.failed("SetBase")
}

func (f *openForge) PRView(_ context.Context, pr int, _ ...string) (model.PullRequest, error) {
	key := "PRView:" + strconv.Itoa(pr)
	if len(f.linked) > 0 {
		key += ":linked" + strconv.Itoa(len(f.linked))
	}

	base, ok := f.bases[pr]
	if !ok {
		base = "round-1"
	}

	return model.PullRequest{BaseRefName: &base}, f.failed(key)
}

func newOpenForge() *openForge {
	return &openForge{open: map[string]int{}, merged: map[string]int{}, def: "main", bodies: map[int]string{}, stacks: map[int]string{}, bases: map[int]string{}, linkMake: "S_1"}
}

func openOver(f forge.Forge) pulls {
	return pulls{projects: map[string]config.Project{"p": {}}, forge: func(model.Project) (forge.Forge, error) { return f, nil }}
}

func TestPullsOpen_OpensOneDraftAndAResumeFindsIt(t *testing.T) {
	t.Parallel()

	f := newOpenForge()
	req := flow.OpenRequest{Title: "Fix 5", Body: "text", Base: "round-1"}

	first, err := openOver(f).Open(t.Context(), "p", "bb-5", req)
	require.NoError(t, err)
	assert.True(t, first.Created)

	again, err := openOver(f).Open(t.Context(), "p", "bb-5", req)
	require.NoError(t, err)
	assert.False(t, again.Created)
	assert.Equal(t, first.Number, again.Number)
	require.Len(t, f.created, 1, "a resume opens no second pull request")
	assert.Equal(t, model.NewPull{Head: "bb-5", Base: "round-1", Title: "Fix 5", Body: "text"}, f.created[0])
	assert.Empty(t, f.setBody, "the body is not written again")
}

func TestPullsOpen_TheBodyOfANewPullRequestIsTheBodyOfTheCallWhateverTheBaseIs(t *testing.T) {
	t.Parallel()

	for _, base := range []string{"main", "round-1"} {
		for _, body := range []string{"text", "text\n\nCloses #5", "text\n\nAddresses #5", ""} {
			f := newOpenForge()
			_, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Body: body, Base: base})
			require.NoError(t, err)
			require.Len(t, f.created, 1)
			assert.Equal(t, body, f.created[0].Body, base)
		}
	}
}

func TestPullsOpen_AnOpenPullRequestIsNotWrittenWhateverItsBodyHolds(t *testing.T) {
	t.Parallel()

	for _, held := range []string{"what a person wrote\n\nsee also #3", "intro\nCloses #5\noutro", "Addresses #5", ""} {
		f := newOpenForge()
		f.open["bb-5"] = 9
		f.bodies[9] = held

		got, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Body: "body of the workflow", Base: "round-1"})
		require.NoError(t, err)
		assert.False(t, got.Created)
		assert.Empty(t, f.setBody, held)
		assert.Equal(t, held, f.bodies[9], held)
		assert.Empty(t, f.created, held)
	}
}

func TestPullsOpen_AResumeAfterACrashBetweenTheCreateAndTheLinkLinksTheStack(t *testing.T) {
	t.Parallel()

	f := newOpenForge()
	f.open["bb-4"] = 20
	f.open["bb-5"] = 9
	f.bodies[9] = "Addresses #5"
	f.stacks[20], f.stacks[9] = "S_0", ""

	got, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Base: "round-1", Parent: "bb-4"})
	require.NoError(t, err)
	assert.False(t, got.Created)
	assert.Equal(t, 9, got.Number)
	assert.Equal(t, []string{"20>9"}, f.linked)
	assert.Equal(t, "S_1", got.Stack)
}

func TestPullsOpen_AStackedChildIsBasedOnTheBranchOfItsParentAndKeepsTheBodyOfTheCall(t *testing.T) {
	t.Parallel()

	f := newOpenForge()
	f.open["bb-4"] = 20

	_, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Body: "text", Base: "main", Parent: "bb-4"})
	require.NoError(t, err)
	assert.Equal(t, "bb-4", f.created[0].Base)
	assert.Equal(t, "text", f.created[0].Body)
}

func TestPullsOpen_ADependentGoesIntoTheStackOfItsParent(t *testing.T) {
	t.Parallel()

	f := newOpenForge()
	f.open["bb-4"] = 20

	got, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Base: "round-1", Parent: "bb-4"})
	require.NoError(t, err)
	assert.Equal(t, "S_1", got.Stack)
	assert.Equal(t, []string{"20>51"}, f.linked)
	assert.Equal(t, []string{"round-1"}, f.linkBases, "the first link of a stack carries the base of the round")
	assert.NotEqual(t, "main", f.bases[20], "the link leaves the bottom on the branch of the round")
	assert.Equal(t, "bb-4", f.created[0].Base, "the dependent is based on the branch of its parent")

	// A resume finds both pull requests in one stack and links nothing.
	again, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Base: "round-1", Parent: "bb-4"})
	require.NoError(t, err)
	assert.Equal(t, "S_1", again.Stack)
	assert.Len(t, f.linked, 1)
}

func TestPullsOpen_AParentWithAnOpenAndAMergedPullRequestGivesAStackOnTheOpenOne(t *testing.T) {
	t.Parallel()

	f := newOpenForge()
	f.open["bb-4"], f.merged["bb-4"] = 20, 19

	got, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Base: "round-1", Parent: "bb-4"})
	require.NoError(t, err)
	assert.Equal(t, "S_1", got.Stack)
	assert.Equal(t, []string{"20>51"}, f.linked)
	assert.Equal(t, "bb-4", f.created[0].Base)
}

func TestPullsOpen_ARowThatTheForgeGivesTwiceIsOnePullRequest(t *testing.T) {
	t.Parallel()

	f := newOpenForge()
	f.others = map[string][]model.PullRequest{
		"bb-4": {pullIn(20, "OPEN", false), pullIn(20, "OPEN", false)}, "bb-5": {pullIn(30, "OPEN", false), pullIn(30, "OPEN", false)},
	}

	got, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Base: "round-1", Parent: "bb-4"})
	require.NoError(t, err)
	assert.Equal(t, 30, got.Number)
	assert.False(t, got.Created)
	assert.Equal(t, []string{"20>30"}, f.linked)
}

func TestPullsOpen_ALinkThatMovesTheBaseIsUnstackedRestoredAndLinkedAgain(t *testing.T) {
	t.Parallel()

	f := newOpenForge()
	f.open["bb-4"] = 20
	f.movesFirst = true

	got, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Base: "round-1", Parent: "bb-4"})
	require.NoError(t, err)
	assert.Equal(t, "S_1", got.Stack)
	assert.Equal(t, []int{20}, f.unstacked)
	assert.Equal(t, []string{"20>51", "20>51"}, f.linked)
	assert.Equal(t, []string{"round-1", "round-1"}, f.linkBases, "the second link carries the base too")
	assert.Equal(t, "round-1", f.bases[20], "the base is back on the branch of the round")
}

func TestPullsOpen_ALinkThatMovesTheBaseTwiceIsAnError(t *testing.T) {
	t.Parallel()

	f := newOpenForge()
	f.open["bb-4"] = 20
	f.stubborn = true

	_, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Base: "round-1", Parent: "bb-4"})
	require.ErrorIs(t, err, errBaseMoved)
	assert.Len(t, f.linked, 2, "the link is repaired once and never a third time")
}

func TestPullsOpen_AParentInAStackLinksWithNoBaseAndKeepsItsOwn(t *testing.T) {
	t.Parallel()

	f := newOpenForge()
	f.open["bb-4"] = 20
	f.stacks[20] = "S_1"
	f.bases[20] = "bb-3"

	got, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Base: "round-1", Parent: "bb-4"})
	require.NoError(t, err)
	assert.Equal(t, "S_1", got.Stack)
	assert.Equal(t, []string{""}, f.linkBases, "only the first link of a stack names the base")
	assert.Equal(t, "bb-3", f.bases[20])
}

func TestPullsOpen_ALinkOntoAParentInAStackThatMovesItsBaseIsAnError(t *testing.T) {
	t.Parallel()

	f := newOpenForge()
	f.open["bb-4"] = 20
	f.stacks[20] = "S_1"
	f.bases[20] = "bb-3"
	f.stubborn = true

	_, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Base: "round-1", Parent: "bb-4"})
	require.ErrorIs(t, err, errBaseMoved)
	assert.Empty(t, f.unstacked, "a stack with other pull requests in it is never taken apart")
}

func TestPullsOpen_ABottomOnAnotherBranchIsRelinkedWithItsOwnBase(t *testing.T) {
	t.Parallel()

	f := newOpenForge()
	f.open["bb-4"] = 20
	f.bases[20] = "feature"

	got, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Base: "round-1", Parent: "bb-4"})
	require.NoError(t, err)
	assert.Equal(t, "S_1", got.Stack)
	assert.Equal(t, []string{"round-1", "feature"}, f.linkBases, "the relink carries the base read before the first link")
	assert.Equal(t, "feature", f.bases[20])
	assert.Equal(t, []int{20}, f.unstacked)
}

func TestPullsOpen_AnUnstackThatLeavesTheStackInPlaceIsAnError(t *testing.T) {
	t.Parallel()

	f := newOpenForge()
	f.open["bb-4"] = 20
	f.movesFirst = true
	f.keepStack = true

	_, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Base: "round-1", Parent: "bb-4"})
	require.ErrorIs(t, err, errStillStacked)
	assert.Len(t, f.linked, 1, "no second link onto a stack that is still there")
}

func TestPullsOpen_AStackOnTheDefaultBranchKeepsItsBase(t *testing.T) {
	t.Parallel()

	f := newOpenForge()
	f.open["bb-4"] = 20
	f.bases[20] = "main"

	got, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Base: "main", Parent: "bb-4"})
	require.NoError(t, err)
	assert.Equal(t, "S_1", got.Stack)
	assert.Equal(t, []string{"main"}, f.linkBases)
	assert.Empty(t, f.unstacked)
	assert.Equal(t, "main", f.bases[20])
}

func TestPullsOpen_AParentWithNoBaseInTheAnswerIsAnError(t *testing.T) {
	t.Parallel()

	f := newOpenForge()
	f.open["bb-4"] = 20
	f.bases[20] = ""

	_, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Base: "round-1", Parent: "bb-4"})
	require.ErrorIs(t, err, errNoBase)
}

func TestPullsOpen_AStackThatDoesNotShowOneIdIsAnError(t *testing.T) {
	t.Parallel()

	f := newOpenForge()
	f.open["bb-4"] = 20
	f.linkMake = ""

	_, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Base: "round-1", Parent: "bb-4"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not in one stack")
}

func TestPullsOpen_AParentThatMergedOrHasNoPullRequest(t *testing.T) {
	t.Parallel()

	f := newOpenForge()
	f.merged["bb-4"] = 20

	got, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Base: "round-1", Parent: "bb-4"})
	require.NoError(t, err)
	assert.Empty(t, got.Stack)
	assert.Empty(t, f.linked)
	assert.Equal(t, "round-1", f.created[0].Base, "a merged parent leaves the base as given")

	_, err = openOver(newOpenForge()).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Base: "round-1", Parent: "bb-9"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bb-9")
}

func TestPullsOpen_APullRequestOfAForkIsNeitherTheParentNorTheDraftOfTheItem(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		merged map[string]int
		open   map[string]int
		base   string
		linked []string
	}{
		"beside a merged one of the parent": {merged: map[string]int{"bb-4": 19}, open: map[string]int{}, base: "round-1"},
		"beside an open one of the parent":  {open: map[string]int{"bb-4": 20}, base: "bb-4", linked: []string{"20>51"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newOpenForge()
			f.open, f.merged, f.linkMake = tc.open, tc.merged, "S1"
			f.others = map[string][]model.PullRequest{"bb-4": openForks(60, 10), "bb-5": openForks(80, 10)}

			got, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Base: "round-1", Title: "t", Parent: "bb-4"})

			require.NoError(t, err)
			assert.True(t, got.Created, "the pull request of the fork on the branch of the item is not its draft")
			require.Len(t, f.created, 1)
			assert.Equal(t, tc.base, f.created[0].Base)
			assert.Equal(t, tc.linked, f.linked)
		})
	}
}

func TestPullsOpen_AParentWithOnlyThePullRequestOfAForkHasNone(t *testing.T) {
	t.Parallel()

	for name, mark := range map[string]func(*openForge){
		"an open one":  func(f *openForge) { f.others = map[string][]model.PullRequest{"bb-4": openForks(66, 1)} },
		"a merged one": func(f *openForge) { f.others = map[string][]model.PullRequest{"bb-4": {pullIn(66, "MERGED", true)}} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newOpenForge()
			mark(f)

			_, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Base: "round-1", Title: "t", Parent: "bb-4"})

			require.ErrorIs(t, err, errParentNoPull)
			assert.Empty(t, f.created)
		})
	}
}

func TestPullsOpen_AForkOfAListedAccountIsNeitherTheParentNorTheDraftOfTheItem(t *testing.T) {
	t.Parallel()

	listed := pullIn(66, "OPEN", true)
	listed.Listed = true

	parent := newOpenForge()
	parent.others = map[string][]model.PullRequest{"bb-4": {listed}}

	_, err := openOver(parent).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Base: "round-1", Title: "t", Parent: "bb-4"})

	require.ErrorIs(t, err, errParentNoPull)
	assert.Empty(t, parent.created)

	own := newOpenForge()
	own.others = map[string][]model.PullRequest{"bb-5": {listed}}

	got, err := openOver(own).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Base: "round-1", Title: "t"})

	require.NoError(t, err)
	assert.True(t, got.Created, "the item gets its own draft")
	assert.NotEqual(t, listed.Number, got.Number)
	require.Len(t, own.created, 1)
}

func TestPullsOpen_AnAnswerThatDoesNotTellThePullRequestOfTheParentIsAnError(t *testing.T) {
	t.Parallel()

	noHead, noState := pullIn(20, "OPEN", false), pullIn(20, "OPEN", false)
	noHead.CrossRepository, noState.State = nil, nil

	for name, tc := range map[string]struct {
		rows []model.PullRequest
		want error
		text string
	}{
		"no repository of the head": {rows: []model.PullRequest{noHead}, want: model.ErrHeadUnknown, text: "pull request 20"},
		"no state":                  {rows: []model.PullRequest{noState}, want: errNoState, text: "pull request 20"},
		"two open ones":             {rows: []model.PullRequest{pullIn(20, "OPEN", false), pullIn(21, "OPEN", false)}, want: errManyPull, text: "2 open"},
		"two merged ones":           {rows: []model.PullRequest{pullIn(20, "MERGED", false), pullIn(21, "MERGED", false)}, want: errManyPull, text: "2 merged"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newOpenForge()
			f.others = map[string][]model.PullRequest{"bb-4": tc.rows}

			_, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Base: "round-1", Title: "t", Parent: "bb-4"})

			require.ErrorIs(t, err, tc.want)
			require.ErrorContains(t, err, tc.text)
			assert.Empty(t, f.created)
		})
	}
}

func TestPullsOpen_AFailedCallOfTheForgeIsAnErrorAndNeverAGuess(t *testing.T) {
	t.Parallel()

	tests := []struct {
		key   string
		setup func(f *openForge)
	}{
		{"BranchPulls:bb-4", func(*openForge) {}},
		{"BranchPulls:bb-5", func(f *openForge) { f.open["bb-4"] = 20 }},
		{"CreatePR", func(f *openForge) { f.open["bb-4"] = 20 }},
		{"StackID:20", func(f *openForge) { f.open["bb-4"] = 20 }},
		{"StackID:51", func(f *openForge) { f.open["bb-4"] = 20 }},
		{"LinkStack", func(f *openForge) { f.open["bb-4"] = 20 }},
		{"StackID:20:linked", func(f *openForge) { f.open["bb-4"] = 20 }},
		{"PRView:20", func(f *openForge) { f.open["bb-4"] = 20 }},
		{"PRView:20:linked1", func(f *openForge) { f.open["bb-4"] = 20 }},
		{"PRView:20:linked2", func(f *openForge) { f.open["bb-4"] = 20; f.movesFirst = true }},
		{"StackID:20:linked:unstacked", func(f *openForge) { f.open["bb-4"] = 20; f.movesFirst = true }},
		{"LinkStack:2", func(f *openForge) { f.open["bb-4"] = 20; f.movesFirst = true }},
		{"Unstack", func(f *openForge) { f.open["bb-4"] = 20; f.movesFirst = true }},
		{"SetBase", func(f *openForge) { f.open["bb-4"] = 20; f.movesFirst = true }},
	}

	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			t.Parallel()

			f := newOpenForge()
			f.fail = map[string]bool{tt.key: true}
			tt.setup(f)

			_, err := openOver(f).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Body: "x", Base: "round-1", Parent: "bb-4"})
			require.ErrorIs(t, err, errFake)
		})
	}
}

func TestPullsOpen_AProjectThatTheConfigLacksIsRefused(t *testing.T) {
	t.Parallel()

	_, err := openOver(newOpenForge()).Open(t.Context(), "nope", "bb-5", flow.OpenRequest{Title: "t", Base: "main"})
	require.ErrorIs(t, err, errUnknownProject)
}

type plainForge struct{ forge.Forge }

func (plainForge) BranchPulls(context.Context, string) ([]model.PullRequest, error) { return nil, nil }

// stackless is the openForge with its stack calls hidden: it opens pull requests and has no native stacks.
type stackless struct {
	forge.Forge
	forge.Opener
}

func TestPullsOpen_ForgeWithoutStacksOpensOnTheParentBranch(t *testing.T) {
	t.Parallel()

	f := newOpenForge()
	f.open["bb-4"] = 20

	got, err := openOver(stackless{Forge: f, Opener: f}).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Base: "round-1", Parent: "bb-4"})

	require.NoError(t, err)
	assert.Equal(t, "bb-4", f.created[0].Base, "the child is based on the branch of its parent")
	assert.Empty(t, got.Stack, "a forge with no native stacks makes no stack")
	assert.Empty(t, f.linked)
	assert.Empty(t, f.unstacked)
}

func TestPullsOpen_AForgeThatCannotOpenIsAnError(t *testing.T) {
	t.Parallel()

	_, err := openOver(plainForge{}).Open(t.Context(), "p", "bb-5", flow.OpenRequest{Title: "t", Base: "main"})
	require.ErrorIs(t, err, forge.ErrNoCapability)
}

func labeledOver(f forge.Forge, label string) pulls {
	project := config.Project{Project: model.Project{PRLabel: label}}

	return pulls{projects: map[string]config.Project{"p": project}, forge: func(model.Project) (forge.Forge, error) { return f, nil }}
}

func TestPullsOpen_TheDraftOfAnItemCarriesTheLabelOfTheProjectAndAReplayOpensNoSecondOne(t *testing.T) {
	t.Parallel()

	f := newOpenForge()
	req := flow.OpenRequest{Title: "Fix 5", Body: "text", Base: "round-1"}

	first, err := labeledOver(f, "made-by-beehest").Open(t.Context(), "p", "bb-5", req)
	require.NoError(t, err)
	assert.True(t, first.Created)
	require.Len(t, f.created, 1)
	assert.Equal(t, "made-by-beehest", f.created[0].Label)

	again, err := labeledOver(f, "made-by-beehest").Open(t.Context(), "p", "bb-5", req)
	require.NoError(t, err)
	assert.False(t, again.Created, "a replay of the recorded open finds the pull request")
	assert.Len(t, f.created, 1)
}

func TestPullsOpen_AProjectLabelOtherThanTheDefaultIsTheLabelOfTheDraft(t *testing.T) {
	t.Parallel()

	f := newOpenForge()

	_, err := labeledOver(f, "by-the-engine").Open(t.Context(), "p", "bb-6", flow.OpenRequest{Title: "Fix 6", Base: "round-1"})
	require.NoError(t, err)
	require.Len(t, f.created, 1)
	assert.Equal(t, "by-the-engine", f.created[0].Label)
}
