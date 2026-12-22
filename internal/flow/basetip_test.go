package flow

import (
	"bytes"
	"context"
	"log/slog"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/landing"
)

// tipHost is a batch host that serves only the read of the tip of a base. The other methods of the host panic when a test calls them.
// tips are the answers in order, and the last one answers every later call. asked holds the project, the item and the base of each call.
type tipHost struct {
	batchHost

	mu    sync.Mutex
	tips  []landing.Tip
	err   error
	asked [][3]string
}

func (h *tipHost) Tip(_ context.Context, project, item, base string) (landing.Tip, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.asked = append(h.asked, [3]string{project, item, base})

	if h.err != nil || len(h.tips) == 0 {
		return landing.Tip{}, h.err
	}

	tip := h.tips[0]
	if len(h.tips) > 1 {
		h.tips = h.tips[1:]
	}

	return tip, nil
}

func (h *tipHost) calls() [][3]string {
	h.mu.Lock()
	defer h.mu.Unlock()

	return append([][3]string{}, h.asked...)
}

// baseTipFlow is a workflow file whose main passes the commit and the tree that the call `call` read to the command seen.
func baseTipFlow(call string) string {
	return "def main(item):\n    t = " + call + "\n    command(name = \"seen\", run = [\"seen\", t.commit, t.tree])\n"
}

func TestBaseTip_ReturnsTheCommitAndTheTreeOfTheBase(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	host := &tipHost{tips: []landing.Tip{{Commit: "c0ffee", Tree: "7ee"}}}
	h.batch = host
	engine := h.engine(t)

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, baseTipFlow(`base_tip(base = "main", members = [], name = "t")`)), modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{"c0ffee", "7ee"}, seenBy(t, h))
	assert.Equal(t, [][3]string{{testProject, testItem, "main"}}, host.calls(), "the call reads the base it names, once, for the project and the item of the run")
	assert.Contains(t, stepNames(t, engine), "base_tip:t#1")
}

func TestBaseTip_MakesTheWorktreeOfTheItemBeforeTheRead(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	made := &ensureLog{}
	h.trees = &fakeTrees{dir: t.TempDir(), ensured: made}
	host := &tipHost{tips: []landing.Tip{{Commit: "c0ffee", Tree: "7ee"}}}
	h.batch = host

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, baseTipFlow(`base_tip(base = "main", members = [])`)), modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{testItem}, made.all(), "the tip is fetched into the worktree, so the call makes it first")
}

func TestBaseTip_AWorktreeThatCannotBeMadeEndsTheStepBeforeTheRead(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.trees = &fakeTrees{ensureErr: errFake}
	host := &tipHost{tips: []landing.Tip{{Commit: "c0ffee", Tree: "7ee"}}}
	h.batch = host

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, baseTipFlow(`base_tip(base = "main", members = [])`)), modeOff())

	require.ErrorIs(t, err, errFake)
	require.ErrorContains(t, err, "find the folder of item "+testItem)
	assert.Empty(t, host.calls(), "no read runs without the worktree")
}

func TestBaseTip_AReadThatFailsEndsTheStepAndNeverGivesAnEmptyTip(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.batch = &tipHost{err: errFake}

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, baseTipFlow(`base_tip(base = "main", members = [])`)), modeOff())

	require.ErrorIs(t, err, errFake)
	require.ErrorContains(t, err, "read the tip of main")
	assert.Empty(t, h.commands.ranBy(testItem), "the run ends at the read")
}

func TestBaseTip_ATipWithNoCommitIsAFailedRead(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.batch = &tipHost{tips: []landing.Tip{{Tree: "7ee"}}}

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, baseTipFlow(`base_tip(base = "main", members = [])`)), modeOff())

	require.ErrorIs(t, err, errEmptyTip)
	assert.Empty(t, h.commands.ranBy(testItem), "the run ends at the read")
}

func TestBaseTip_ABuildWithNoBatchHostFailsTheCall(t *testing.T) {
	t.Parallel()

	_, err := newHarness(t).engine(t).RunFile(testItem, testProject, writeFlow(t, baseTipFlow(`base_tip(base = "main", members = [])`)), modeOff())

	require.ErrorIs(t, err, errNoBaseTipReader)
}

func TestBaseTip_AnEmptyBaseIsRefusedBeforeAnyRead(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	host := &tipHost{}
	h.batch = host

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, baseTipFlow(`base_tip(base = "", members = [])`)), modeOff())

	require.ErrorContains(t, err, "base must not be empty")
	assert.Empty(t, host.calls())
}

func TestBaseTip_ACallWithAnArgumentOfTheWrongTypeIsRefusedByTheBuiltin(t *testing.T) {
	t.Parallel()

	s := &script{e: &Engine{deps: Deps{Batch: &tipHost{}}}}

	_, err := s.baseTip(starlark.NewBuiltin(baseTipKind, nil), nil, []starlark.Tuple{{starlark.String("base"), starlark.MakeInt(9)}})

	require.ErrorContains(t, err, "base_tip")
}

func TestBaseTip_AReplayReturnsTheFirstReadNotAFreshOne(t *testing.T) {
	t.Parallel()

	file := writeFlow(t, "def main(item):\n    t = base_tip(base = \"main\", members = [], name = \"t\")\n    wait(name = \"ask\", question = \"go?\")\n    command(name = \"seen\", run = [\"seen\", t.commit, t.tree])\n")
	h := newHarness(t)
	host := &tipHost{tips: []landing.Tip{{Commit: "first", Tree: "t1"}, {Commit: "second", Tree: "t2"}}}
	h.batch = host
	interrupted(t, h, file)

	next := h.engine(t)
	client := h.client(t, testVersion)
	done := runInBackground2(next, file)

	waitOn(t, ownerAsks(t, h))
	require.NoError(t, client.Reply(testItem, Reply{Text: "yes"}))
	require.NoError(t, receive(t, done).err)

	assert.Equal(t, []string{"first", "t1"}, seenBy(t, h), "the tip of the first read comes back, whatever the forge says now")
	assert.Len(t, host.calls(), 1, "the replay reads the forge no second time")
}

func TestBaseTip_AFailedReadOfAMemberIsLoggedAndItsReasonHoldsNoErrorText(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	s := &script{e: &Engine{logger: slog.New(slog.NewTextHandler(&out, nil)), deps: Deps{Preflight: newCodeReads(map[string]string{"2": readFails})}}, in: ItemInput{Item: testItem, Project: testProject}}

	refused := s.refusedMembers(t.Context(), []string{"1", "2"})

	require.Len(t, refused, 1)
	assert.Equal(t, "2", refused[0].Item)
	assert.NotContains(t, refused[0].Reason, errFake.Error(), "a workflow posts the reason under the credential of the owner")
	assert.Contains(t, out.String(), errFake.Error(), "the log has the cause")
	assert.Contains(t, out.String(), "member=2")
}

func TestBaseTip_APinnedRunRefusesNoMember(t *testing.T) {
	t.Parallel()

	reads := newCodeReads(map[string]string{"2": "CONTRIBUTOR"})
	s := &script{e: &Engine{deps: Deps{Preflight: reads}}, in: ItemInput{Item: testItem, Project: testProject}, foreignHost: "box"}

	assert.Empty(t, s.refusedMembers(t.Context(), []string{"1", "2"}), "every build of the run is on the credential-free host")
	assert.Empty(t, reads.calls())
}

func TestBaseTip_ARecordThatIsNoTipIsAnError(t *testing.T) {
	t.Parallel()

	_, err := baseTipResult(map[string]any{refusedField: "not a list"})

	require.ErrorContains(t, err, "read the record of base_tip")
}

func TestBaseTip_ACallThatDoesNotNameItsMembersIsRefusedBeforeAnyRead(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ call, refusal string }{
		"no keyword":          {call: `base_tip(base = "main")`, refusal: "base_tip needs the `members` keyword. Add members = ... to the call."},
		"None from a value":   {call: `base_tip(base = "main", members = {}.get("members"))`, refusal: "members must be a list of item ids, not None. Give members = [] when the run folds no pull request"},
		"hidden in a mapping": {call: `base_tip(**{"base": "main"})`, refusal: "members"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			host := &tipHost{tips: []landing.Tip{{Commit: "c0ffee", Tree: "7ee"}}}
			h.batch = host

			_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, baseTipFlow(test.call)), modeOff())

			require.ErrorContains(t, err, test.refusal)
			assert.Empty(t, host.calls(), "no branch is fetched")
		})
	}
}
