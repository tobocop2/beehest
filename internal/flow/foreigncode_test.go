package flow

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/landing"
	"github.com/tobocop2/beehest/internal/model"
)

// readFails is the association of a cell whose read of the author fails, and noPull the one of a cell with no pull request.
const (
	readFails = "READ_FAILS"
	noPull    = "NO_PULL"
)

// codeReads is a preflight reader that answers who wrote a pull request. The key of an answer is the item, or #N for a call that names the number N.
// A key with no answer is a pull request of the owner. asked lists the keys of the calls.
type codeReads struct {
	*fakePreflight

	mu      sync.Mutex
	answers map[string]string
	asked   []string
}

func newCodeReads(answers map[string]string) *codeReads {
	return &codeReads{fakePreflight: &fakePreflight{}, answers: answers}
}

func (c *codeReads) PullAuthor(_ context.Context, _, item string, pr int) (model.Authored, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	key := item
	if pr != 0 {
		key = "#" + strconv.Itoa(pr)
	}

	c.asked = append(c.asked, key)

	switch answer := c.answers[key]; answer {
	case readFails:
		return model.Authored{}, errFake
	case noPull:
		return model.Authored{}, nil
	case "":
		return model.Authored{Number: 70, Association: model.AssociationOwner}, nil
	default:
		return model.Authored{Number: 70, Association: model.Association(answer)}, nil
	}
}

func (c *codeReads) answer(key, association string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.answers[key] = association
}

func (c *codeReads) calls() []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return append([]string(nil), c.asked...)
}

// foreignPulls is a preflight reader for which every pull request comes from another account.
type foreignPulls struct{ preflighter }

func (foreignPulls) PullAuthor(context.Context, string, string, int) (model.Authored, error) {
	return model.Authored{Number: testPull, Association: model.AssociationContributor}, nil
}

// fetchThenBuild fetches pull request 41, then runs a command in the item folder and the gate at the head of the pull request.
const fetchThenBuild = "f = pr_fetch(pr = 41, name = \"f\")\ncommand(name = \"build\", run = [\"make\"], at = \"\")\ngate(name = \"check\", at = f.head)\n"

func TestForeignCode_ARunOfAnOwnItemFetchesOnlyAPullRequestOfTheOwner(t *testing.T) {
	t.Parallel()

	const advice = `Review it in a run of its own item, on a build host with credentials = "none": beehest run <item>`

	for name, test := range map[string]struct{ author, refusal string }{
		"the owner":         {author: "OWNER"},
		"a contributor":     {author: "CONTRIBUTOR", refusal: "pull request #41 was not fetched: it comes from another account (CONTRIBUTOR)"},
		"a member":          {author: "MEMBER", refusal: "pull request #41 was not fetched: it comes from another account (MEMBER)"},
		"nobody":            {author: "NONE", refusal: "pull request #41 was not fetched: it comes from another account (NONE)"},
		"a failed read":     {author: readFails, refusal: "pull request #41 was not fetched: beehest cannot read who wrote it"},
		"no pull request":   {author: noPull, refusal: "pull request #41 was not fetched: beehest found no such pull request"},
		"an unknown author": {author: "SOMEBODY", refusal: "pull request #41 was not fetched: it comes from another account"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, _ := foreignHarness(t, originOf("issue", "OWNER"))
			h.preflight = newCodeReads(map[string]string{"#41": test.author})

			err := runInSandbox(t, h, fetchThenBuild)

			if test.refusal == "" {
				require.NoError(t, err)
				assert.Len(t, h.forge.fetched, 1, "the owner's own pull request is fetched")
				assert.Len(t, h.commands.ran(), 1, "control: the command after the fetch runs")
				assert.NotEmpty(t, h.gate.gateHosts(), "control: the gate after the fetch runs")

				return
			}

			require.ErrorContains(t, err, test.refusal)
			require.ErrorContains(t, err, advice)
			assert.Empty(t, h.forge.fetched, "nothing is fetched")
			assert.Empty(t, h.commands.ran(), "no command runs after the refusal")
			assert.Empty(t, h.gate.gateHosts(), "no gate runs after the refusal")
		})
	}
}

func TestForeignCode_ABuildThatCannotReadTheAuthorFetchesNothing(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, bodyFlow(fetchThenBuild)), modeOff())

	require.ErrorIs(t, err, errNoPreflight)
	assert.Empty(t, h.forge.fetched)
	assert.Empty(t, h.commands.ran())
}

func TestForeignCode_ARunPinnedToTheCredentialFreeHostStillFetches(t *testing.T) {
	t.Parallel()

	h, _ := foreignHarness(t, originOf("issue", "CONTRIBUTOR"))
	h.preflight = foreignPulls{h.preflight}
	h.forge.fetchHead = "c0ffee"

	require.NoError(t, runInSandbox(t, h, fetchThenBuild))

	assert.Len(t, h.forge.fetched, 1)
	assert.Equal(t, []string{"box"}, buildHosts(h), "the command after the fetch runs on the credential-free host")
	assert.Equal(t, []string{"box"}, slices.Compact(h.gate.gateHosts()), "and so does the gate")
}

func TestForeignCode_AProgramGateOfAPinnedRunIsRefusedAtTheFetchedHead(t *testing.T) {
	t.Parallel()

	h, _ := foreignHarness(t, originOf("issue", "CONTRIBUTOR"))
	h.preflight = foreignPulls{h.preflight}
	h.forge.fetchHead = "c0ffee"

	err := runInSandbox(t, h, "f = pr_fetch(pr = 41)\ngate(run = [\"make\"], at = f.head)\n")

	require.ErrorContains(t, err, "at cannot be used together with run and host")
	require.ErrorContains(t, err, "Use gate with at and no run", "the author set no host, so the text names a call that works here")
	assert.Len(t, h.forge.fetched, 1, "control: the pinned run fetches the pull request")
	assert.Empty(t, h.commands.ran(), "the program starts nowhere")
	assert.Empty(t, h.gate.gateHosts())
}

func TestForeignCode_ACommandOfAPinnedRunRunsAtTheFetchedHeadOnlyOnTheCredentialFreeHost(t *testing.T) {
	t.Parallel()

	h, _ := foreignHarness(t, originOf("issue", "CONTRIBUTOR"))
	h.preflight = foreignPulls{h.preflight}
	h.forge.fetchHead = "c0ffee"

	require.NoError(t, runInSandbox(t, h, "f = pr_fetch(pr = 41)\ncommand(run = [\"make\"], at = f.head)\n"))

	assert.Equal(t, []string{"box"}, buildHosts(h), "the program never runs on this machine")
	require.Len(t, h.commands.requests, 1)
	assert.NotEmpty(t, h.commands.requests[0].Host, "the request goes to a host")
	assert.Equal(t, "c0ffee", h.commands.requests[0].At)
}

func TestForeignCode_AReplayKeepsTheFetchThatTheFirstRunJudged(t *testing.T) {
	t.Parallel()

	file := writeFlow(t, bodyFlow("f = pr_fetch(pr = 41, name = \"f\")\nwait(name = \"ask\", question = \"go?\")\ncommand(name = \"seen\", run = [\"seen\", f.head], at = \"\")"))
	h := newHarness(t)
	h.forge.fetchHead = "c0ffee"
	reads := newCodeReads(map[string]string{})
	h.preflight = reads
	interrupted(t, h, file)
	reads.answer("#41", readFails)

	next := h.engine(t)
	client := h.client(t, testVersion)
	done := runInBackground2(next, file)

	waitOn(t, ownerAsks(t, h))
	require.NoError(t, client.Reply(testItem, Reply{Text: "yes"}))
	require.NoError(t, receive(t, done).err, "the replay reads the record and judges nothing again")

	assert.Equal(t, []string{"c0ffee"}, seenBy(t, h))
	assert.Equal(t, []string{"#41"}, reads.calls(), "the author is read once")
	assert.Len(t, h.forge.fetched, 1)
}

func TestForeignCode_AForeignMemberOfABatchIsRejectedBeforeAnyGateAndTheOthersLand(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ author, reason string }{
		"a contributor":   {author: "CONTRIBUTOR", reason: "its pull request comes from another account (CONTRIBUTOR), and a batch builds only pull requests of the owner and of the accounts that the project lists"},
		"a member":        {author: "MEMBER", reason: "its pull request comes from another account (MEMBER), and a batch builds only pull requests of the owner and of the accounts that the project lists"},
		"a failed read":   {author: readFails, reason: "beehest cannot read who wrote its pull request. The log of the engine has the cause. Run the batch again"},
		"no pull request": {author: noPull, reason: "it has no pull request, so nothing says who wrote its code"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := libRig(t)
			reads := newCodeReads(map[string]string{"3": test.author})
			rig.h.preflight = reads

			require.NoError(t, rig.libWalk(t, rig.libCall("1 3", "")))

			assert.Equal(t, "report 1 3:"+test.reason+"  1  ", rig.libReport(t))
			assert.Equal(t, []string{"1"}, rig.merger.landed())
			assert.Equal(t, []string{"1", "3"}, reads.calls(), "each member is judged once")

			for _, tree := range rig.gate.ran() {
				assert.NotContains(t, rig.repo.must(t, "ls-tree", "--name-only", tree), "three.txt", "no gate runs on a tree with the file of the foreign member")
			}

			for _, ran := range rig.h.commands.ran() {
				if !strings.HasPrefix(ran, "report ") {
					assert.NotContains(t, ran, rig.heads["3"], "no git command folds the head of the foreign member")
				}
			}
		})
	}
}

func TestForeignCode_ABatchOfForeignMembersOnlyRunsNoGate(t *testing.T) {
	t.Parallel()

	rig := libRig(t)
	rig.h.preflight = newCodeReads(map[string]string{"1": "NONE", "3": "NONE"})

	require.NoError(t, rig.libWalk(t, rig.libCall("1 3", "")))

	assert.Empty(t, rig.gate.ran())
	assert.Empty(t, rig.merger.landed())
}

// refusedTipFlow reads the tip for two members and, after a question, passes each refused one to the command seen.
const refusedTipFlow = `t = base_tip(base = "main", members = ["1", "2"], name = "t")
wait(name = "ask", question = "go?")
command(name = "seen", run = ["seen"] + [r.item + "=" + r.reason.split(" ")[0] for r in t.refused])`

func TestForeignCode_AReplayKeepsTheMembersThatTheFirstRunRefused(t *testing.T) {
	t.Parallel()

	file := writeFlow(t, bodyFlow(refusedTipFlow))
	h := newHarness(t)
	h.batch = &tipHost{tips: []landing.Tip{{Commit: "c0ffee", Tree: "7ee"}}}
	reads := newCodeReads(map[string]string{"2": "NONE"})
	h.preflight = reads
	interrupted(t, h, file)
	reads.answer("2", "OWNER")
	reads.answer("1", "NONE")

	next := h.engine(t)
	client := h.client(t, testVersion)
	done := runInBackground2(next, file)

	waitOn(t, ownerAsks(t, h))
	require.NoError(t, client.Reply(testItem, Reply{Text: "yes"}))
	require.NoError(t, receive(t, done).err)

	assert.Equal(t, []string{"2=its"}, seenBy(t, h), "the first judgement holds, whatever the forge says now")
	assert.Equal(t, []string{"1", "2"}, reads.calls())
}

func TestForeignCode_AMemberThatIsNoItemIdIsRefusedBeforeAnyRead(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ members, refusal string }{
		"not an item id": {members: `["#1"]`, refusal: "#1"},
		"not a text":     {members: `[int("1")]`, refusal: "members must hold strings only"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			host := &tipHost{tips: []landing.Tip{{Commit: "c0ffee", Tree: "7ee"}}}
			reads := newCodeReads(map[string]string{})
			h.batch, h.preflight = host, reads

			_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, bodyFlow("ids = "+test.members+"\nbase_tip(base = \"main\", members = ids)")), modeOff())

			require.ErrorContains(t, err, test.refusal)
			assert.Empty(t, reads.calls())
			assert.Empty(t, host.calls())
		})
	}
}

// otherAccountPull is the reader of the example rig for a pull request of another account: the read of the pull request carries the author, as the reader of the build gives it.
type otherAccountPull struct{ foreignPulls }

func (f otherAccountPull) ReadPull(ctx context.Context, project, item string, author bool) (model.PullFacts, error) {
	facts, err := f.foreignPulls.ReadPull(ctx, project, item, author)
	facts.Association = model.AssociationContributor

	return facts, err
}

func TestForeignCode_TheExampleStillReviewsAForeignPullRequestInItsPinnedRun(t *testing.T) {
	t.Parallel()

	rig, world, file := routeRig(t, "dev", "OPEN", "[]")
	identify(t, rig.dir)
	rig.h.preflight = otherAccountPull{foreignPulls{preflightOver{world}}}
	rig.h.hosts = failingHosts{}
	rig.project.Forge, rig.project.BuildHost, rig.project.BuildHosts = "github", "box", []string{"box"}
	rig.project.ClusterHosts = map[string]*model.HostConfig{"box": {Credentials: model.HostCredentialsNone}}

	engine := rig.h.engine(t)
	in, err := pinnedInput(engine.checker, testItem, testProject, file, RunSandbox(model.SandboxOn))
	require.NoError(t, err)

	in.Entry = "pipeline"
	result, err := engine.run(in)

	require.NoError(t, err)
	assert.Equal(t, "foreign", childOf(t, result).Reason)
	assert.Len(t, rig.h.forge.fetched, 1, "the pinned run fetches the foreign head")
	assert.Equal(t, 1, reviewAgents(rig), "and the review agent reads it")
}
