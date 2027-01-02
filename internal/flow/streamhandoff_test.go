package flow

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/preflight"
)

// These tests cover the hand-off of an approved pull request from a stream that builds to the stream that merges.

// handedHead is the head that the stub children of a building stream approve.
const handedHead = "0123456789012345678901234567890123456789"

// approvingPipeline replaces the entry pipeline of the example with a child that records one command. A child of a building stream returns an approved head, and a child of the stream land returns none.
const approvingPipeline = `
def pipeline(item):
    command(name = "stub", run = ["stub", item.id])
    stream = _item_stream(item, facts())
    value = {"item": item.id, "head": "` + handedHead + `", "approved": stream != "land", "reason": "", "host_losses": 0, "pr": 7, "closes": [], "findings": []}

    return _streamed(value, stream)
`

// labelForge is the fake forge over the queue of a rig: a label edit moves the label of the item in the queue, and a review that it posts shows in the next read of the reviews.
type labelForge struct {
	*fakeForge

	q *fakeQueue
}

func (f *labelForge) Review(ctx context.Context, project, item string, pr int, req ReviewRequest) (int, error) {
	number, err := f.fakeForge.Review(ctx, project, item, pr, req)
	if err != nil {
		return number, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.feedback.Reviews = append(f.feedback.Reviews, noteBy(model.AssociationOwner, req.Head, req.Text))

	return number, nil
}

func (f *labelForge) Tag(_ context.Context, _, _ string, req TagRequest) (TagResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.tagAsked = append(f.tagAsked, req)

	if f.tagErr != nil {
		return TagResult{}, f.tagErr
	}

	f.q.mu.Lock()
	defer f.q.mu.Unlock()

	out := TagResult{Number: req.Number}

	for i := range f.q.items {
		item := &f.q.items[i]
		if item.ID != strconv.Itoa(req.Number) {
			continue
		}

		for _, name := range req.Add {
			if !slices.Contains(item.Labels, name) {
				out.Added = append(out.Added, name)
			}
		}

		kept := slices.DeleteFunc(slices.Clone(item.Labels), func(name string) bool { return slices.Contains(req.Remove, name) })
		item.Labels = slices.Concat(kept, out.Added)
		out.Labels = slices.Clone(item.Labels)
	}

	out.Changed = len(out.Added) > 0

	return out, nil
}

// noteBy is a comment review at the head by an account that stands to the repository as `by`.
func noteBy(by model.Association, head, text string) model.Review {
	return model.Review{State: model.ReviewCommented, CommitID: head, Body: &text, AuthorAssociation: by}
}

// handOffRig is streamRoundRig with a child that approves for the stream build, over a forge that moves the label of the item.
func handOffRig(t *testing.T, items string) *roundRig {
	t.Helper()

	rig := streamRigOf(t, stubbedRoundOf(t, items, approvingPipeline))
	shortChain(t, rig)
	overLabels(t, rig)

	return rig
}

// overLabels starts the engine of the rig over a labelForge.
func overLabels(t *testing.T, rig *roundRig) {
	t.Helper()

	rig.last = rig.engineWith(t, func(deps *Deps) { deps.Forge = &labelForge{fakeForge: rig.h.forge, q: rig.q} })
}

// nameItem gives the item 1 of the rig another id.
func (r *roundRig) nameItem(id string) {
	r.q.items[0].ID = id
	r.h.items.byItem[id] = map[string]string{"id": id, "title": "a title", "body": "a body"}
}

// handedNotes are the reviews that the fake forge recorded, as item|head|event|text, where the item is the round item and the number of the pull request. The key is left out, because it holds the id of the run.
func handedNotes(rig *roundRig) []string {
	var notes []string

	for _, row := range rig.h.forge.reviewed {
		parts := strings.Split(row, "|")
		notes = append(notes, strings.Join([]string{parts[1], parts[3], parts[4], parts[5]}, "|"))
	}

	return notes
}

// lastWaiting is the text of the last pass that waited.
func lastWaiting(t *testing.T, rig *roundRig, stream string) string {
	t.Helper()

	engine := cmpEngine(t, rig)
	_, err := rig.lastResult(engine, rig.followKey(t, engine, model.StreamItem(stream, "main"), model.StreamKey(stream, "main")))
	require.NoError(t, err)
	require.NotEmpty(t, rig.questions, "the stream waits")

	return rig.questions[len(rig.questions)-1]
}

func TestStreams_ANonMergingPassWritesNothingToTheBase(t *testing.T) {
	t.Parallel()

	rig := handOffRig(t, "1")
	rig.setRound("next_base", "round-v")
	integrationState(rig, "MERGED")

	message := lastWaiting(t, rig, "build")

	assert.Len(t, commandsNamed(rig, "stub"), 1, "the pass starts the item of the stream")
	assert.Empty(t, commandsNamed(rig, syncProgram), "the pass syncs no trunk into the base")
	assert.Empty(t, commandsNamed(rig, landProgram), "the pass lands no sync")
	assert.Empty(t, commandsNamed(rig, integrationProgram), "the pass asks for no integration pull request")
	assert.Empty(t, commandsNamed(rig, cutProgram), "the start of the round cuts no next round")
	assert.Empty(t, rig.merger.landed(), "the pass lands nothing")
	assert.NotContains(t, message, "integration pull request")
	assert.Contains(t, message, "beehest round continue main --stream build")
}

// An open pass of a building stream that recorded the sync of the old file goes on with that sync. Its next pass is a new run and syncs nothing.
func TestStreams_AnOpenPassOfTheOldFileKeepsItsSync(t *testing.T) {
	t.Parallel()

	rig := streamRigOf(t, newRoundRig(t, ""))
	pass := passID(model.StreamKey("build", syncRoundBase), 1, 1)

	names := resumedSyncPass(t, rig, model.StreamItem("build", syncRoundBase), pass, `not patched("non-merging-pass")`, "True")

	assert.Contains(t, names, "round_sync:sync-again-1#", "the pass went on with the sync that it recorded")
	assert.NotContains(t, names, "DBOS.patch-non-merging-pass", "a run that passed the call records no marker")
}

func TestStreams_TheMergingPassStillSyncsAndAsksForTheIntegrationPullRequest(t *testing.T) {
	t.Parallel()

	rig := handOffRig(t, "1")

	lastWaiting(t, rig, "land")

	assert.NotEmpty(t, commandsNamed(rig, syncProgram), "the merging stream syncs the base")
	assert.NotEmpty(t, commandsNamed(rig, integrationProgram), "the merging stream keeps the integration pull request")
}

func TestStreams_ADoneApprovedRowIsHandedOnceWithLabelAndComment(t *testing.T) {
	t.Parallel()

	rig := handOffRig(t, "1")

	message := lastWaiting(t, rig, "build")

	note := "stream/build/main#pr7|" + handedHead + "|comment|Handed from build at " + handedHead + " to land."
	assert.Equal(t, []string{note}, handedNotes(rig), "one note on the pull request, at the approved head")
	assert.Equal(t, []TagRequest{{Number: 1, Add: []string{"land"}, Remove: []string{"build"}}}, rig.h.forge.tagAsked, "one label move on the issue of the item")
	assert.Equal(t, []string{"land"}, rig.q.items[0].Labels)
	assert.Contains(t, message, "Handed items that await the stream land: 1.")
	assert.Contains(t, message, "0 done", "the pass after the hand-off read the queue again, and the item left it")

	lastWaiting(t, rig, "build")

	assert.Len(t, rig.h.forge.reviewed, 1, "a later continue of the stream writes no second note")
	assert.Len(t, rig.h.forge.tagAsked, 1, "and moves no label again")

	assert.Equal(t, 2, runStream(t, rig, "land"), "the merging stream starts the handed item")
	assert.Contains(t, lastWaiting(t, rig, "build"), "Handed items that await the stream land: 0.", "an item that the merging stream started awaits nothing")
}

func TestStreams_AHandOffThatStoppedBeforeTheLabelIsFinishedWithNoSecondNote(t *testing.T) {
	t.Parallel()

	rig := handOffRig(t, "1")
	rig.h.forge.tagErr = errFake

	message := lastWaiting(t, rig, "build")

	assert.Contains(t, message, "Item 1 is approved and not handed to land: ")
	assert.Contains(t, message, errFake.Error(), "the waiting text names the cause")
	assert.Len(t, rig.h.forge.reviewed, 1)
	assert.Equal(t, []string{"build"}, rig.q.items[0].Labels, "the row stays with the stream")

	rig.h.forge.tagErr = nil

	lastWaiting(t, rig, "build")

	assert.Len(t, rig.h.forge.reviewed, 1, "the next pass finds the note and posts no second one")
	assert.Equal(t, []string{"land"}, rig.q.items[0].Labels, "the next pass finishes the hand-off")
	assert.Len(t, commandsNamed(rig, "stub"), 1, "the item does not run again for it")
}

func TestStreams_ANoteThatIsNotOursAtTheApprovedHeadIsNoHandOffNote(t *testing.T) {
	t.Parallel()

	text := "Handed from build at " + handedHead + " to land."

	for name, review := range map[string]model.Review{
		"the note of another account": noteBy(model.AssociationContributor, handedHead, text),
		"our note at another head":    noteBy(model.AssociationOwner, strings.Repeat("a", 40), text),
		"another text of ours":        noteBy(model.AssociationOwner, handedHead, "A review."),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := handOffRig(t, "1")
			rig.h.forge.feedback.Reviews = []model.Review{review}

			lastWaiting(t, rig, "build")

			assert.Len(t, rig.h.forge.reviewed, 1, "the pass posts its own note")
			assert.Equal(t, []string{"land"}, rig.q.items[0].Labels)
		})
	}
}

// A run in the sandbox with a credential-free build host reads the text of other accounts, so the text alone does not say whose note it is.
func TestStreams_AForeignNoteWithTextIsNoHandOffNote(t *testing.T) {
	t.Parallel()

	for by, posted := range map[model.Association]int{model.AssociationContributor: 1, model.AssociationOwner: 0} {
		t.Run(string(by), func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.hosts = checkedHosts{}
			h.facts = func(project string) model.Project {
				return model.Project{Name: project, Repo: "o/r", Vars: roundVars(streamsRound(nil))}
			}
			h.forge.feedback = PullFeedback{Number: 7, Reviews: []model.Review{noteBy(by, handedHead, "Handed from build at "+handedHead+" to land.")}}

			main := `def main(item):
    hand_over(struct(rows = [struct(item = "1", value = ` + streamRunValue("build", "") + `)], free = 1), "build", facts(), settings(facts(), "build"), 1)
    command(name = "seen", run = ["seen", pr_feedback(name = "after", pr = 7).reviews[0]["text"]])
`
			_, err := h.engine(t).RunFile(testItem, testProject, exampleWithMain(t, main), RunSandbox(model.SandboxOn))
			require.NoError(t, err)

			require.Contains(t, seenBy(t, h), handedHead, "the run reads the text of the note")
			assert.Len(t, h.forge.reviewed, posted)
		})
	}
}

func TestStreams_AnApprovedRowThatCannotBeHandedStaysAndIsNamed(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		change func(rig *roundRig)
		want   string
		notes  int
	}{
		"the head moved": {func(rig *roundRig) { rig.h.forge.reviewErr = errFake }, "Item 1 is approved and not handed to land: " + errFake.Error(), 1},
		"the merging stream has no label": {func(rig *roundRig) {
			rig.setRound("streams", map[string]any{"land": map[string]any{"items": []any{"2"}}, "build": map[string]any{"label": "build"}})
		}, "has no label. Add the item to vars.round.streams.land.items", 0},
		"the id is no issue number": {func(rig *roundRig) { rig.nameItem("bb-1") }, "Item bb-1 is approved and not handed to land: its id is no issue number", 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := handOffRig(t, "1")
			c.change(rig)

			message := lastWaiting(t, rig, "build")

			assert.Contains(t, message, c.want)
			assert.Len(t, rig.h.forge.reviewed, c.notes)
			assert.Empty(t, rig.h.forge.tagAsked, "no label moves")
			assert.Equal(t, []string{"build"}, rig.q.items[0].Labels)
		})
	}
}

func TestStreams_ARowThatTheStreamDidNotApproveIsNotHanded(t *testing.T) {
	t.Parallel()

	rig := streamRoundRig(t)
	overLabels(t, rig)

	message := lastWaiting(t, rig, "build")

	assert.Len(t, commandsNamed(rig, "stub"), 1)
	assert.Empty(t, rig.h.forge.reviewed)
	assert.Empty(t, rig.h.forge.tagAsked)
	assert.Contains(t, message, "Handed items that await the stream land: 0.")
	assert.NotContains(t, message, "is approved and not handed", "no review approved the row")
}

func TestStreams_ABuildingStreamOfItemsAddsTheLabelOfTheMergerAndRemovesNone(t *testing.T) {
	t.Parallel()

	rig := handOffRig(t, "1")
	rig.setRound("streams", map[string]any{"land": map[string]any{"label": "land"}, "build": map[string]any{"items": []any{"1"}}})

	lastWaiting(t, rig, "build")

	require.Len(t, rig.h.forge.tagAsked, 1)
	assert.Equal(t, []string{"land"}, rig.h.forge.tagAsked[0].Add)
	assert.Empty(t, rig.h.forge.tagAsked[0].Remove)
}

func TestStreams_ThreeStreamsTwoHandOffsOneMerger(t *testing.T) {
	t.Parallel()

	rig := handOffRig(t, "1 2")
	rig.setRound("streams", map[string]any{"land": map[string]any{"label": "land"}, "build": map[string]any{"label": "build"}, "chores": map[string]any{"label": "chores"}})
	rig.q.items[1].Labels = []string{"chores"}

	assert.Contains(t, lastWaiting(t, rig, "build"), "await the stream land: 1.")
	assert.Contains(t, lastWaiting(t, rig, "chores"), "await the stream land: 1.", "a stream counts its own hand-offs only")
	assert.Equal(t, []string{"land"}, rig.q.items[0].Labels)
	assert.Equal(t, []string{"land"}, rig.q.items[1].Labels)
	assert.Equal(t, []string{"stub 1", "stub 2"}, commandsNamed(rig, "stub"), "each builder ran its own item")

	assert.Equal(t, 4, runStream(t, rig, "land"), "the one merging stream starts both handed items")
}

func TestStreams_AHandOffReplaysAfterACrashAndWritesOnce(t *testing.T) {
	t.Parallel()

	for _, on := range []string{"review", "tag"} {
		t.Run("after the "+on, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.facts = func(project string) model.Project {
				return model.Project{Name: project, Repo: "o/r", Vars: roundVars(streamsRound(nil))}
			}

			item := queueItem("1", model.SeverityP1)
			item.Labels = []string{"build"}
			q := &fakeQueue{items: []model.Item{item}}
			deps := h.deps()
			deps.Forge = &crashForge{forge: &keyedForge{labelForge{fakeForge: h.forge, q: q}}, crash: newCrash(t, h), on: on}

			main := `def main(item):
    over = hand_over(struct(rows = [struct(item = "1", value = ` + streamRunValue("build", "") + `)], free = 1), "build", facts(), settings(facts(), "build"), 1)
    command(name = "seen", run = ["seen", str(len(over.kept))])
`
			crashFileAndResume(t, h, deps, exampleWithMain(t, main))

			assert.Equal(t, []string{"0"}, seenBy(t, h), "the row is handed after the resume")
			assert.Len(t, h.forge.feedback.Reviews, 1, "the pull request holds one note")
			assert.Equal(t, []string{"land"}, q.items[0].Labels, "the label moved once")
		})
	}
}

// keyedForge posts one review for each key, as the forge does.
type keyedForge struct{ labelForge }

func (f *keyedForge) Review(ctx context.Context, project, item string, pr int, req ReviewRequest) (int, error) {
	f.mu.Lock()
	again := slices.ContainsFunc(f.reviewed, func(row string) bool { return strings.Contains(row, "|"+req.Key+"|") })
	f.mu.Unlock()

	if again {
		return pr, nil
	}

	return f.labelForge.Review(ctx, project, item, pr, req)
}

func TestSettings_StreamsOverTheLocalTrackerAreRefused(t *testing.T) {
	t.Parallel()

	for tracker, refused := range map[string]bool{"local": true, "github": false} {
		t.Run(tracker, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.facts = func(project string) model.Project {
				return model.Project{Name: project, Tracker: model.TrackerName(tracker), Vars: roundVars(streamsRound(nil))}
			}

			_, err := h.engine(t).RunFile(testItem, testProject, exampleWithMain(t, "def main(item):\n    settings(facts(), \"build\")\n"), modeOff())

			if !refused {
				require.NoError(t, err)

				return
			}

			require.ErrorContains(t, err, "REFUSE: vars.round.streams is set, and the local tracker keeps no labels")
		})
	}
}

// handedRig is a pull request that the stream build built and approved with the whole pipeline, whose item then carries the label of the merging stream.
type handedRig struct {
	*agentRig

	world  *shipWorld
	q      *fakeQueue
	engine *Engine
	file   string
	built  int // the agents that the building stream started
}

// newHandedRig runs the item for the stream build and moves the label. verdicts names the verdict of each review of the merging stream, from 1.
func newHandedRig(t *testing.T, verdicts func(review int) string) *handedRig {
	t.Helper()

	return newHandedRigWith(t, verdicts, func(*agentRig) {}, func(_ *agentRig, run func() (ItemResult, error)) (ItemResult, error) { return run() })
}

// newHandedRigWith is newHandedRig with the change `prepare` to the rig before its engine starts, and with `build` around the run of the building stream.
func newHandedRigWith(t *testing.T, verdicts func(review int) string, prepare func(rig *agentRig), build func(rig *agentRig, run func() (ItemResult, error)) (ItemResult, error)) *handedRig {
	t.Helper()

	first := 0
	rig, file := exampleRig(t, func(review int) string {
		if first == 0 || review <= first {
			return "approve"
		}

		return verdicts(review - first)
	})
	world := &shipWorld{pull: preflightPull(t, rig.head, nil)}
	rig.h.preflight = preflightOver{world}
	rig.h.writer = newFakeWriter()
	opensAsDraft(t, rig, world)

	answered := rig.h.commands.reply
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if slices.Equal(request.Run, []string{"git", "rev-parse", "HEAD"}) {
			return CommandOutput{Stdout: rig.head + "\n"}, nil
		}

		return answered(request)
	}

	q := streamsOn(rig, "build")
	prepare(rig)

	handed := &handedRig{agentRig: rig, world: world, q: q, engine: rig.h.engine(t), file: file}

	result, err := build(rig, func() (ItemResult, error) { return runPipeline(handed.engine, file) })
	require.NoError(t, err)
	require.True(t, childOf(t, result).Approved, "the building stream approves the pull request")

	handed.built = len(rig.h.agents.seen())
	first = reviewsOf(rig.h.agents.seen())
	q.items[0].Labels = []string{"land"}

	return handed
}

// streamsOn gives the round of the rig the streams land and build, and the test item the label. It returns the queue that holds the item.
func streamsOn(rig *agentRig, label string) *fakeQueue {
	item := queueItem(testItem, model.SeverityP1)
	item.Labels = []string{label}
	q := &fakeQueue{items: []model.Item{item}}
	rig.h.queue = q
	rig.setRound("label", nil)
	rig.setRound("streams", map[string]any{"land": map[string]any{"label": "land"}, "build": map[string]any{"label": "build"}})
	rig.setRound("merge_stream", "land")

	return q
}

// reviewsOf counts the review agents of the requests.
func reviewsOf(requests []AgentRequest) int {
	return len(slices.DeleteFunc(slices.Clone(requests), func(request AgentRequest) bool { return !strings.Contains(request.Prompt, reviewMarker) }))
}

// land runs the item for the merging stream and returns its result with the agents that this run started.
func (r *handedRig) land(t *testing.T) (ItemResult, []AgentRequest) {
	t.Helper()

	before := len(r.h.agents.seen())
	result, err := runPipeline(r.engine, r.file)
	require.NoError(t, err, "a stop is a result and not an error")

	return result, r.h.agents.seen()[before:]
}

func TestStreams_AnOpenRunOfTheOldFileReplaysWithNoReadOfTheHandOff(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		guard string
		reads int
	}{
		"a run of the old file":     {`if stream != "" and round_settings["merge"] and patched("handed-route"):`, 0},
		"a run of the current file": {"", 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, _, file := routeRig(t, "owner", "OPEN", "[]")
			streamsOn(rig, "land")

			names := resumedPipelineRun(t, rig, file, c.guard, "if False:")

			assert.Equal(t, c.reads, countPrefixed(names, "run_read:handed-run"), "%v", names)
		})
	}
}

func TestStreams_TheHandedRouteStopsAtTheIntakeOfAClosedOrHeldPullRequest(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		over   map[string]any
		code   int
		step   string
		reason string
	}{
		"a merged pull request":            {map[string]any{"state": "MERGED"}, preflight.Merged.Code(), "preflight:handed-intake", "already MERGED"},
		"a closed pull request":            {map[string]any{"state": "CLOSED"}, preflight.Closed.Code(), "preflight:handed-intake", "CLOSED"},
		"a head that moved after the hand": {map[string]any{shipHeadKey: strings.Repeat("c", 40)}, preflight.HeadMoved.Code(), "preflight:handed-intake", "head"},
		"a base that changed":              {map[string]any{"baseRefName": "main"}, preflight.BaseChanged.Code(), "preflight:handed-intake", "main"},
		"the hold label":                   {map[string]any{"labels": []any{map[string]any{"name": "hold"}}}, stopHeld.Code(), "claim_stop:handed-intake", "hold"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newHandedRig(t, func(int) string { return "approve" })
			rig.world.pull = preflightPull(t, rig.head, mergeOver(map[string]any{"isDraft": true}, c.over))

			result, agents := rig.land(t)

			assert.Empty(t, agents, "a stop starts no agent")
			require.NotNil(t, result.Stopped)
			assert.Equal(t, c.step, result.Stopped.Step)
			assert.Equal(t, c.code, result.Stopped.RC)
			assert.Contains(t, result.Stopped.Output, c.reason)
			assert.False(t, childOf(t, result).Approved, "nothing lands on the approval of the building stream")
		})
	}
}

func TestStreams_AHandedPullRequestOfAnotherAuthorIsNeverApproved(t *testing.T) {
	t.Parallel()

	rig := newHandedRig(t, func(int) string { return "approve" })
	rig.world.pull = preflightPull(t, rig.head, map[string]any{"isDraft": true, "author": map[string]any{"login": "dev"}})

	result, _ := rig.land(t)

	assert.False(t, childOf(t, result).Approved)
}

// numberedPull is preflightOver with another number for the pull request of the item. With number 0 it answers as preflightOver does.
type numberedPull struct {
	preflightOver

	number int
}

func (p *numberedPull) ReadPull(ctx context.Context, project, item string, author bool) (model.PullFacts, error) {
	facts, err := p.preflightOver.ReadPull(ctx, project, item, author)
	if p.number != 0 {
		facts.Number = p.number
	}

	return facts, err
}

func TestStreams_AnotherPullRequestOfTheItemStopsTheHandedRoute(t *testing.T) {
	t.Parallel()

	reads := &numberedPull{}
	rig := newHandedRigWith(t, func(int) string { return "approve" }, func(rig *agentRig) {
		over, ok := rig.h.preflight.(preflightOver)
		require.True(t, ok)

		reads.preflightOver = over
		rig.h.preflight = reads
	}, func(_ *agentRig, run func() (ItemResult, error)) (ItemResult, error) { return run() })
	rig.world.pull = preflightPull(t, rig.head, nil)
	reads.number = testPull + 1

	result, agents := rig.land(t)

	assert.Empty(t, agents)
	require.NotNil(t, result.Stopped)
	assert.Equal(t, "handed", result.Stopped.Step)
	assert.Contains(t, result.Stopped.Output, "the hand-off is for pull request 7, and the item has pull request 8")
}

// A person can claim the item after the building stream finished it. The claim holds the item before any review, and the hand-off stays in the value for the attempt after the hold.
func TestStreams_AClaimInACommentHoldsTheHandedItem(t *testing.T) {
	t.Parallel()

	reader := &fakeReader{}
	writer := newFakeWriter()
	rig := newHandedRigWith(t, func(int) string { return "approve" }, func(rig *agentRig) {
		rig.h.reader = reader
		rig.h.writer = writer
		rig.h.hosts = failingHosts{}
	}, func(_ *agentRig, run func() (ItemResult, error)) (ItemResult, error) { return run() })

	reader.comments = map[string][]model.ItemComment{testItem: {aMemberSays("I am taking this one")}}
	answered := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := answered(request)
		if strings.Contains(request.Prompt, claimAuditMarker) {
			rig.putOutputs(request.OutputFile, map[string]string{"hold": "claimed in a comment (comment 1)"})
		}

		return result
	}

	before := len(writer.statuses)
	in, err := pinnedInput(rig.engine.checker, testItem, testProject, rig.file, RunSandbox(model.SandboxOn))
	require.NoError(t, err)

	in.Entry = "pipeline"
	result, err := rig.engine.run(in)
	require.NoError(t, err)

	assert.Equal(t, "claimed", childOf(t, result).Reason)
	assert.Equal(t, []string{testProject + "|" + testItem + "|hold"}, writer.statuses[before:])
	assert.Len(t, rig.h.agents.seen()[rig.built:], 1, "the claim audit is the only agent of the run")
	assert.Contains(t, string(childKeys(t, result)["handed"]), rig.head, "the value keeps the hand-off")
}

func TestStreams_TheReviewOfTheHandedRouteReadsTheDomainRulingOfTheOwner(t *testing.T) {
	t.Parallel()

	rig := newHandedRigWith(t, func(int) string { return "approve" }, func(rig *agentRig) {
		rig.h.items.fields["body"] = oneDomainBody
		rig.h.agents.audit = func(AgentRequest) (string, agent.Outcome) { return domainSubject, agent.OutcomeExited }
	}, func(rig *agentRig, run func() (ItemResult, error)) (ItemResult, error) {
		return answerHoldsWhileRunning(t, rig.h, domainForAny, run)
	})

	_, agents := rig.land(t)

	require.Positive(t, reviewsOf(agents))
	assert.Contains(t, dataOf(t, rig.agentRig, reviewMarker), `"domain_ruling":"`+domainForAny+`"`)
	assert.Len(t, rig.h.agents.audited(), 1, "the merging stream asks the owner nothing again")
}

func TestStreams_AFolderAtAnotherCommitStopsTheHandedRoute(t *testing.T) {
	t.Parallel()

	rig := newHandedRig(t, func(int) string { return "approve" })
	answered := rig.h.commands.reply
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if slices.Equal(request.Run, []string{"git", "rev-parse", "HEAD"}) {
			return CommandOutput{Stdout: strings.Repeat("d", 40) + "\n"}, nil
		}

		return answered(request)
	}

	result, agents := rig.land(t)

	assert.Empty(t, agents)
	require.NotNil(t, result.Stopped)
	assert.Equal(t, "handed", result.Stopped.Step)
	assert.Equal(t, 12, result.Stopped.RC)
	assert.Contains(t, result.Stopped.Output, strings.Repeat("d", 40))
}

func TestStreams_TheHandedRouteReviewsTheHeadWithNoImplementStep(t *testing.T) {
	t.Parallel()

	rig := newHandedRig(t, func(int) string { return "approve" })
	reports := func() int {
		return len(slices.DeleteFunc(rig.h.commands.ranBy(testItem), func(run string) bool { return !strings.HasPrefix(run, "remedy report ") }))
	}
	built := reports()
	require.Positive(t, built, "the building stream checks the report of its own lane")

	result, agents := rig.land(t)

	assert.Equal(t, built, reports(), "no agent of the merging stream wrote a report yet, so there is none to check")
	require.Nil(t, result.Stopped, "the draft that the building stream opened is no stop")
	require.NotEmpty(t, agents)

	for _, request := range agents {
		for _, marker := range []string{planMarker, implementMarker, sweepMarker, fixMarker} {
			assert.NotContains(t, request.Prompt, marker, "the merging stream plans, builds and sweeps nothing")
		}

		assert.Empty(t, request.Resume, "each review starts with no session of the builder")
	}

	assert.Positive(t, reviewsOf(agents), "the merging stream reviews the pull request itself")

	child := childOf(t, result)
	assert.True(t, child.Approved)
	assert.Equal(t, rig.head, child.Head)
	assert.Equal(t, testPull, child.PR)
	assert.JSONEq(t, `"land"`, string(childKeys(t, result)["stream"]), "the approval is the one of the merging stream")
	assert.Len(t, rig.h.forge.opened, 1, "the merging stream opens no pull request")
}

func TestStreams_AFixOfTheHandedRouteStartsFreshAndIsReviewedAgain(t *testing.T) {
	t.Parallel()

	// Two candidates in all, and the full review (the second one) sends the first of them back. The candidate that the building stream used must not count for the merging stream.
	rig := newHandedRig(t, func(review int) string {
		if review == 2 {
			return "changes"
		}

		return "approve"
	})
	rig.setRound("fix_rounds", oneFixRound)

	result, agents := rig.land(t)

	fixes := slices.DeleteFunc(slices.Clone(agents), func(request AgentRequest) bool { return !strings.Contains(request.Prompt, fixMarker) })
	require.Len(t, fixes, 1)
	assert.Empty(t, fixes[0].Resume, "no session of the builder comes with the hand-off")
	assert.True(t, childOf(t, result).Approved)
}

func TestStreams_AMergerRunThatDidNotApproveKeepsTheHandOffForItsNextAttempt(t *testing.T) {
	t.Parallel()

	rig := newHandedRig(t, func(review int) string {
		if review == 1 {
			return "reject"
		}

		return "approve"
	})

	rejected, _ := rig.land(t)
	require.Equal(t, "rejected", childOf(t, rejected).Reason)

	result, agents := rig.land(t)

	assert.True(t, childOf(t, result).Approved)
	assert.Equal(t, len(agents), reviewsOf(agents), "the next attempt reviews the pull request and starts no other agent")
}

func TestStreams_ALabelWithNoRecordedApprovalIsNoHandOff(t *testing.T) {
	t.Parallel()

	rig := newHandedRig(t, func(int) string { return "approve" })

	for name, value := range map[string]string{
		"a run that returned nothing":       "None",
		"a run that approved nothing":       strings.Replace(streamRunValue("build", ""), "True", "False", 1),
		"a run of no configured stream":     streamRunValue("other", ""),
		"a run of the merging stream":       streamRunValue("land", ""),
		"a run with no stream":              streamRunValue("", ""),
		"a head that is no full commit":     strings.Replace(streamRunValue("build", ""), handedHead, "0123456", 1),
		"a run with no pull request number": strings.Replace(streamRunValue("build", ""), `"pr": 7`, `"pr": 0`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "None", handedRecordOf(t, rig.project, value))
		})
	}

	assert.Contains(t, handedRecordOf(t, rig.project, streamRunValue("build", "")), `"stream": "build"`, "the approval of a building stream is a hand-off")
}

// handedRecordOf runs a child that returns the value, then prints what the merging stream reads as the hand-off of its item.
func handedRecordOf(t *testing.T, project model.Project, value string) string {
	t.Helper()

	h := newHarness(t)
	h.facts = func(string) model.Project { return project }

	main := `def first(item):
    return ` + value + `

def main(item):
    gather(spawn(items = ["21"], entry = "first", name = "s"), name = "g", failure = "return")
    command(name = "seen", run = ["seen", str(handed_record(struct(id = "21"), "land", settings(facts(), "land")))])
`
	_, err := h.engine(t).RunFile(testItem, testProject, exampleWithMain(t, main), modeOff())
	require.NoError(t, err)

	ran := h.commands.ranBy(testItem)
	require.Len(t, ran, 1)

	return strings.TrimPrefix(ran[0], "seen ")
}

// landingStreams is a round with streams over the real entries of the example, whose merging stream can land the item 1. change edits the example copy of the rig.
func landingStreams(t *testing.T, change func(text string) string) *roundRig {
	t.Helper()

	rig := streamRigOf(t, newRoundRig(t, "1"))

	text, err := os.ReadFile(rig.file)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(rig.file, []byte(change(string(text))), 0o600))

	head := rig.kids.head("1")

	rig.h.forge.onCreate = func(item string) {
		rig.remote.mu.Lock()
		defer rig.remote.mu.Unlock()

		rig.remote.drafts = map[string]int{item: rig.h.forge.state.Number}
	}

	answered := rig.h.commands.reply
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Item == "1" && slices.Equal(request.Run, []string{"git", "rev-parse", "HEAD"}) {
			return CommandOutput{Stdout: head + "\n"}, nil
		}

		return answered(request)
	}

	overLabels(t, rig)

	return rig
}

func TestExample_AHandedPullRequestIsReviewedGatedAndBatchedByTheMerger(t *testing.T) {
	t.Parallel()

	rig := landingStreams(t, func(text string) string { return text })

	assert.Contains(t, lastWaiting(t, rig, "build"), "Handed items that await the stream land: 1.")
	assert.Empty(t, rig.merger.landed(), "the building stream lands nothing")

	built := len(rig.h.agents.seen())
	gated := len(rig.kids.gated)

	lastWaiting(t, rig, "land")

	var ofItem []AgentRequest

	for _, request := range rig.h.agents.seen()[built:] {
		if request.Item == "1" {
			ofItem = append(ofItem, request)
		}
	}

	assert.Positive(t, reviewsOf(ofItem), "the merging stream reviews the pull request itself")
	assert.Equal(t, len(ofItem), reviewsOf(ofItem), "and starts no other agent on it")
	assert.Greater(t, len(rig.kids.gated), gated, "and gates it itself")
	assert.Equal(t, []string{"1"}, rig.merger.landed(), "the approved pull request lands in the batch of the merging stream")
}

// A run from before the round had streams names no stream in its value. The building stream names the row with a step, and the step lands the approval.
func TestStreams_AnApprovalFromBeforeTheStreamsIsNamedAndItsStepLandsIt(t *testing.T) {
	t.Parallel()

	rig := landingStreams(t, func(text string) string {
		end := "    value[\"sweep\"] = sweep(project)\n\n    return "
		older := strings.Replace(text, end+"_streamed(value, stream)", end+"value", 1)
		require.NotEqual(t, text, older)

		return older
	})

	message := lastWaiting(t, rig, "build")

	assert.Contains(t, message, "Item 1 is approved and not handed to land: the record of its run is no approval of the stream build. Put the label land on it by hand")
	assert.Empty(t, handedNotes(rig))
	assert.Empty(t, rig.h.forge.tagAsked)
	assert.Empty(t, rig.merger.landed())

	rig.q.items[0].Labels = []string{"build", "land"}

	lastWaiting(t, rig, "land")

	assert.Equal(t, []string{"1"}, rig.merger.landed(), "the step that the text names lands the approval")
}

// A stop ends the hand-off: the engine gives no value of a stopped run. The test does what the text tells the owner, at the check of the folder and inside the review loop.
func TestStreams_AfterAStopOfAHandedItemTheStepThatTheTextNamesWorks(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		loop bool // the stop comes after the first review of the merging stream
		text string
	}{
		"the folder is at another commit": {false, "mark it ready before beehest run"},
		"a hold inside the review loop":   {true, "hold"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var broken atomic.Bool

			rig := newHandedRig(t, func(review int) string {
				if review == 1 {
					return "changes"
				}

				return "approve"
			})
			commands, agents := rig.h.commands.reply, rig.h.agents.result
			rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
				if broken.Load() && slices.Equal(request.Run, []string{"git", "rev-parse", "HEAD"}) {
					return CommandOutput{Stdout: strings.Repeat("d", 40) + "\n"}, nil
				}

				return commands(request)
			}
			rig.h.agents.result = func(request AgentRequest) agent.Result {
				if c.loop && strings.Contains(request.Prompt, reviewMarker) {
					rig.world.mu.Lock()
					rig.world.pull = preflightPull(t, rig.head, map[string]any{"isDraft": true, "labels": []any{map[string]any{"name": "hold"}}})
					rig.world.mu.Unlock()
				}

				return agents(request)
			}
			broken.Store(!c.loop)

			result, ran := rig.land(t)

			require.NotNil(t, result.Stopped)
			assert.Contains(t, result.Stopped.Output, c.text)
			assert.Equal(t, c.loop, reviewsOf(ran) > 0)

			broken.Store(false)

			rig.h.agents.result = agents
			rig.world.pull = preflightPull(t, rig.head, map[string]any{"isDraft": true})

			result, ran = rig.land(t)

			require.NotNil(t, result.Stopped, "the hand-off is gone, so the draft stops the next attempt")
			assert.Equal(t, "claim_stop:intake", result.Stopped.Step)
			assert.Empty(t, ran)

			rig.world.pull = preflightPull(t, rig.head, nil)

			result, ran = rig.land(t)

			require.Nil(t, result.Stopped, "the pull request is ready, so the new attempt runs")
			assert.True(t, slices.ContainsFunc(ran, func(request AgentRequest) bool { return strings.Contains(request.Prompt, planMarker) }), "it takes the whole lane")
			assert.True(t, childOf(t, result).Approved)
		})
	}
}

func TestStreams_TheWaitingTextOfTheMergerNamesTheStepAfterAStop(t *testing.T) {
	t.Parallel()

	for _, merger := range []any{map[string]any{"label": "land"}, map[string]any{"items": []any{"1"}}} {
		for stream, named := range map[string]bool{"land": true, "build": false} {
			t.Run(fmt.Sprint(stream, merger), func(t *testing.T) {
				t.Parallel()

				rig := streamRigOf(t, stubbedRoundOf(t, "1", `
def pipeline(item):
    item_stop(name = "stub", step = "handed", code = HANDED_CODE, reason = "STOP: the folder moved")
    return item_value(item, "", False, "stopped", 0)
`))
				shortChain(t, rig)

				other := map[string]any{"label": "other"}
				if named {
					rig.setRound("streams", map[string]any{"land": merger, "build": other})
				} else {
					rig.setRound("streams", map[string]any{"land": other, "build": merger})
				}

				rig.q.items[0].Labels = []string{"land"}

				message := lastWaiting(t, rig, stream)

				assert.Contains(t, message, "STOP: the folder moved")
				assert.Equal(t, named, strings.Contains(message, "If its pull request is still a draft, mark it ready before beehest run"), "only the merging stream takes hand-offs")
			})
		}
	}
}

// The value of a building stream carries the regression count of its plan, so a rise is a rise for the merging stream too.
func TestStreams_ARegressionRiseAgainstThePlanOfTheBuilderHoldsTheHandedItem(t *testing.T) {
	t.Parallel()

	rig := newHandedRig(t, func(int) string { return "approve" })
	answered := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := answered(request)

		if strings.Contains(request.Prompt, fullReview) {
			path := promptOutput(request.Prompt)
			text, err := os.ReadFile(path) //nolint:gosec // the output file that the rig wrote in its own temporary folder
			assert.NoError(t, err)

			outputs := map[string]string{}
			assert.NoError(t, json.Unmarshal(text, &outputs))
			outputs["regressions"] = "3"

			raised, err := json.Marshal(outputs)
			assert.NoError(t, err)
			rig.put(path, string(raised))
		}

		return result
	}

	result, _ := rig.land(t)

	assert.False(t, childOf(t, result).Approved)
}
