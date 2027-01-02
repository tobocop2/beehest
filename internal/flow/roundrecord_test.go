package flow

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/roundintegration"
)

// updateFlow runs a round whose round item run asks for pass 1, which waits for the owner. A later run of the round item asks for the next pass with the state it read, and that pass ends the chain.
const updateFlow = `def main(item):
    p = round_pass()
    if p.number == 1:
        wait(name = "ask", question = "What now?")
    elif p.number == 0 and p.seen == 0:
        next_pass(seen = 1, posted = ["a"])
    elif p.number == 0:
        next_pass(seen = p.seen + 1, posted = p.posted + ["b"])
`

// integrationFlow runs a round whose round item run and its pass 1 each call integration_pull with no pull request.
const integrationFlow = `def main(item):
    p = round_pass()
    integration_pull(base = "integration/s1", into = "main")
    if p.number == 0:
        next_pass()
`

// roundIntegrationCall calls integration_pull with no pull request.
const roundIntegrationCall = "def main(item):\n    integration_pull(base = \"integration/s1\", into = \"main\")\n"

// pullForge is the forge of the pull requests of one round branch into the trunk, by number. It opens the next number.
type pullForge struct {
	mu     sync.Mutex
	states map[int]string
}

func (f *pullForge) PRView(_ context.Context, pr int, _ ...string) (model.PullRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	state := f.states[pr]

	return model.PullRequest{Number: pr, State: &state}, nil
}

func (f *pullForge) PRList(_ context.Context, _ int, args ...string) ([]model.PullRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if slices.Contains(args, "merged") {
		return nil, nil
	}

	var pulls []model.PullRequest

	for pr := 1; pr <= len(f.states); pr++ {
		state := f.states[pr]
		pulls = append(pulls, model.PullRequest{Number: pr, State: &state, CrossRepository: new(bool)})
	}

	return pulls, nil
}

func (f *pullForge) CreatePR(context.Context, model.NewPull) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	pr := len(f.states) + 1
	f.states[pr] = roundintegration.StateOpen

	return pr, nil
}

func (f *pullForge) SetBody(context.Context, int, string) error { return nil }

func (f *pullForge) SetTitle(context.Context, int, string) error { return nil }

// BranchRef says the round branch is on the remote.
func (f *pullForge) BranchRef(context.Context, string) (string, bool, error) {
	return "tip", true, nil
}

// CommitsAhead says the round branch holds a commit that the trunk lacks, so the integration opens its pull request.
func (f *pullForge) CommitsAhead(context.Context, string, string) (int, error) { return 1, nil }

func (f *pullForge) merge(pr int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.states[pr] = roundintegration.StateMerged
}

// integrationRounds runs integration_pull through the integration of the product on a pullForge and keeps each request.
type integrationRounds struct {
	spyRounds

	forge *pullForge
	mu    sync.Mutex
	asked []roundintegration.Request
}

func (r *integrationRounds) Integrate(ctx context.Context, _ string, req roundintegration.Request) (roundintegration.Result, error) {
	r.mu.Lock()
	r.asked = append(r.asked, req)
	r.mu.Unlock()

	return roundintegration.Run(ctx, r.forge, req)
}

func (r *integrationRounds) requests() []roundintegration.Request {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.asked)
}

// openPassOne runs the round item of file on the build of h and returns its engine once pass 1 has read its pass and waits for the owner.
func openPassOne(t *testing.T, h *harness, file string) *Engine {
	t.Helper()

	engine := h.engine(t)
	_, err := engine.RunFile(testRound, testProject, file, modeOff())
	require.NoError(t, err)

	require.True(t, waitUntil(func() bool {
		return slices.ContainsFunc(stepNamesOf(t, engine, passID(testRoundBase, 1, 1)), func(name string) bool { return strings.HasPrefix(name, roundPassKind) })
	}), "pass 1 read its pass and waits for the owner")

	return engine
}

// passStateIn reads the state of pass number of round 1 from the ledger in the state folder of h.
func passStateIn(t *testing.T, h *harness, number int) ledger.PassState {
	t.Helper()

	held, err := ledger.Open(t.Context(), config.Database{}, h.opts.StateDir)
	require.NoError(t, err)

	defer func() { require.NoError(t, held.Close()) }()

	pass, err := held.PassOf(t.Context(), testRoundBase, 1, number)
	require.NoError(t, err)

	return pass.State
}

// secondRunsOfTheRound lists the runs of attempt 2 of the round item.
func secondRunsOfTheRound(t *testing.T, engine *Engine) []dbos.WorkflowStatus {
	t.Helper()

	rows, err := engine.store().List(dbos.WithFilterWorkflowIDPrefix(runID(testRound, 2)))
	require.NoError(t, err)

	return rows
}

func integrationOfRound(t *testing.T, engine *Engine, round int) int {
	t.Helper()

	pr, err := engine.ledger.IntegrationPR(t.Context(), testRoundBase, round)
	require.NoError(t, err)

	return pr
}

func TestRound_AStepsVersionUpdateInTheMiddleOfARoundContinuesFromTheRecord(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	file := writeFlow(t, updateFlow)
	stranded := passID(testRoundBase, 1, 1)
	require.NoError(t, openPassOne(t, h, file).Shutdown(t.Context()), "the stop of the old build leaves pass 1 open, as a SIGTERM does")

	h.opts.Version = otherVersion
	client := h.client(t, otherVersion)
	require.NoError(t, client.RestartRound(t.Context(), testRoundBase), "the new build stops the pass that no build of its version can finish")

	updated := h.engine(t)
	_, err := updated.RunFile(testRound, testProject, file, modeOff())
	require.NoError(t, err)

	next := passID(testRoundBase, 1, 2)
	pollRunState(t, client, next, runDone)

	assert.Equal(t, ledger.Carried{Seen: 2, Posted: []string{"a", "b"}}, passRow(t, updated, 1, 2).Carried, "the run of the new build read the state that the record carried into pass 1")

	number, err := client.OpenRound(t.Context(), testRoundBase)
	require.NoError(t, err)
	assert.Equal(t, 1, number, "the round goes on, and no new round opens")

	rows, err := updated.store().List(dbos.WithFilterWorkflowIDPrefix(passPrefix))
	require.NoError(t, err)

	var oldPasses []string

	for _, row := range rows {
		if row.ApplicationVersion != applicationVersion(otherVersion) {
			oldPasses = append(oldPasses, row.ID+" "+string(row.Status))
		}
	}

	assert.Equal(t, []string{stranded + " " + string(dbos.WorkflowStatusCancelled)}, oldPasses, "one pass of the old build is stranded, and the restart canceled it")
}

func TestRoundClose_ANewRoundOnTheSameBaseOpensANewPassIdAndANewIntegrationPullRequest(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	pulls := &pullForge{states: map[int]string{}}
	writes := &integrationRounds{forge: pulls}
	h.rounds = writes
	engine := h.engine(t)
	client := h.client(t, testVersion)
	file := writeFlow(t, integrationFlow)

	_, err := engine.RunFile(testRound, testProject, file, modeOff())
	require.NoError(t, err)
	pollRunState(t, client, "round-integration/s1-r1-p1", runDone)
	assert.Equal(t, 1, integrationOfRound(t, engine, 1), "round 1 records the pull request that it opened")

	pulls.merge(1)

	closed, err := client.CloseRound(t.Context(), testRoundBase)
	require.NoError(t, err)
	assert.Equal(t, 1, closed)

	_, err = engine.RunFile(testRound, testProject, file, modeOff())
	require.NoError(t, err)
	pollRunState(t, client, "round-integration/s1-r2-p1", runDone)

	assert.Equal(t, passID(testRoundBase, 2, 1), passRow(t, engine, 2, 1).Run, "round 2 records its own pass 1")
	assert.Equal(t, 2, integrationOfRound(t, engine, 2), "round 2 opened a new pull request, and the merged one of round 1 stays with round 1")
	assert.Equal(t, 1, integrationOfRound(t, engine, 1))

	asked := writes.requests()
	require.Len(t, asked, 4)
	assert.True(t, asked[2].OpenOnly, "the first call of round 2 takes no merged pull request")
	assert.Equal(t, 2, asked[3].PR, "pass 1 of round 2 takes the pull request of its round")
}

func TestRoundIntegration_AnItemThatIsNoRoundRecordsNoPullRequest(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	writes := &integrationRounds{forge: &pullForge{states: map[int]string{}}}
	h.rounds = writes
	engine := h.engine(t)

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, roundIntegrationCall), modeOff())
	require.NoError(t, err)

	assert.Equal(t, []roundintegration.Request{{Base: "integration/s1", Into: "main", Forbid: []*regexp.Regexp{}}}, writes.requests(), "the search takes a merged pull request as before")

	_, err = engine.ledger.OpenRound(t.Context(), testRoundBase)
	require.ErrorIs(t, err, ledger.ErrNoRound, "the item opened no round")
}

func TestRoundIntegration_AFailedLedgerReadStopsTheItemAndNamesTheBase(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	writes := &integrationRounds{forge: &pullForge{states: map[int]string{}}}
	h.rounds = writes
	engine := h.engine(t)

	_, err := engine.ledger.DB().ExecContext(t.Context(), `DROP TABLE rounds`)
	require.NoError(t, err)

	result, err := engine.RunFile(testRound, testProject, writeFlow(t, roundIntegrationCall), modeOff())
	require.NoError(t, err)
	require.NotNil(t, result.Stopped, "the failed step stops the item")
	assert.Contains(t, result.Stopped.Output, "base "+testRoundBase+" in the ledger")
	assert.Empty(t, writes.requests(), "no forge call runs without the round")
}

func TestRoundIntegration_AFailedForgeCallInARoundItemStopsTheItemAndRecordsNoPullRequest(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.rounds = &spyRounds{err: errForge}
	engine := h.engine(t)

	result, err := engine.RunFile(testRound, testProject, writeFlow(t, roundIntegrationCall), modeOff())
	require.NoError(t, err)
	require.NotNil(t, result.Stopped, "the failed step stops the item")
	assert.Equal(t, errForge.Error(), result.Stopped.Output)
	assert.Zero(t, integrationOfRound(t, engine, 1))
}

func TestRoundRun_AStartWhileAPassOfThisBuildIsOpenJoinsThePass(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	file := writeFlow(t, updateFlow)
	engine := openPassOne(t, h, file)

	in, err := pinnedInput(engine.checker, testRound, testProject, file, modeOff())
	require.NoError(t, err)

	handle, err := engine.joinOrStart(in)
	require.NoError(t, err)
	assert.Equal(t, passID(testRoundBase, 1, 1), handle.GetWorkflowID(), "the start joins pass 1, the run of the round")
	assert.Empty(t, secondRunsOfTheRound(t, engine), "no second chain of the round starts")
}

func TestRoundRun_AStartOnANewBuildWhileAPassOfTheOldBuildIsOpenIsRefusedAndNamesRoundRestart(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	file := writeFlow(t, updateFlow)
	require.NoError(t, openPassOne(t, h, file).Shutdown(t.Context()), "the stop of the old build leaves pass 1 open, as a SIGTERM does")

	h.opts.Version = otherVersion
	updated := h.engine(t)

	_, err := updated.RunFile(testRound, testProject, file, modeOff())
	require.ErrorIs(t, err, errStranded)
	require.ErrorContains(t, err, passID(testRoundBase, 1, 1))
	require.ErrorContains(t, err, "beehest round restart "+testRoundBase)
	assert.Empty(t, secondRunsOfTheRound(t, updated), "no second chain of the round starts")
}

func TestRoundClose_ARefusedCloseMarksNoPassCanceled(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	require.NoError(t, openPassOne(t, h, writeFlow(t, updateFlow)).Shutdown(t.Context()), "the stop of the old build leaves pass 1 open, as a SIGTERM does")

	_, err := h.client(t, otherVersion).CloseRound(t.Context(), testRoundBase)
	require.ErrorContains(t, err, passID(testRoundBase, 1, 1), "close refuses the open pass of another build")
	assert.Equal(t, ledger.PassState(runRunning), passStateIn(t, h, 1), "the close stops the run of the round before it marks a pass")
}

func TestRoundRestart_MarksTheCanceledPassAndAPassThatNoRunStartedCanceled(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	require.NoError(t, openPassOne(t, h, writeFlow(t, updateFlow)).Shutdown(t.Context()), "the stop of the old build leaves pass 1 open, as a SIGTERM does")

	held, err := ledger.Open(t.Context(), config.Database{}, h.opts.StateDir)
	require.NoError(t, err)
	require.NoError(t, held.SetPass(t.Context(), ledger.Pass{Base: testRoundBase, Round: 1, Number: 2, Run: passID(testRoundBase, 1, 2), State: ledger.PassState(runRunning)}), "next_pass recorded pass 2 and no run started it")
	require.NoError(t, held.Close())

	require.NoError(t, h.client(t, otherVersion).RestartRound(t.Context(), testRoundBase))

	assert.Equal(t, ledger.PassState(runCancelled), passStateIn(t, h, 1), "the restart marks the pass that it canceled")
	assert.Equal(t, ledger.PassState(runCancelled), passStateIn(t, h, 2), "and the pass that no run started")
}
