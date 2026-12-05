package flow

import (
	"context"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/roundintegration"
)

// countForge is the forge of one open integration pull request. It keeps the title that the step writes and the list of merged pull requests that the test grows.
type countForge struct {
	mu     sync.Mutex
	title  string
	merged []model.PullRequest
}

func (f *countForge) PRView(_ context.Context, pr int, _ ...string) (model.PullRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	open := roundintegration.StateOpen

	return model.PullRequest{Number: pr, State: &open, Title: f.title}, nil
}

func (f *countForge) PRList(_ context.Context, _ int, _ ...string) ([]model.PullRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.merged), nil
}

func (f *countForge) CreatePR(context.Context, model.NewPull) (int, error) {
	return 0, nil
}

func (f *countForge) BranchRef(context.Context, string) (string, bool, error) {
	return "tip", true, nil
}

func (f *countForge) CommitsAhead(context.Context, string, string) (int, error) {
	return 1, nil
}

func (f *countForge) SetBody(context.Context, int, string) error { return nil }

func (f *countForge) SetTitle(_ context.Context, _ int, title string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.title = title

	return nil
}

func (f *countForge) merge(number int, head string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	merged := roundintegration.StateMerged
	f.merged = append(f.merged, model.PullRequest{Number: number, Title: "member " + strconv.Itoa(number), HeadRefName: &head, State: &merged})
}

func (f *countForge) titleNow() string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.title
}

// titleRounds runs integration_pull through the integration of the product on a countForge.
type titleRounds struct {
	spyRounds

	forge *countForge
}

func (r *titleRounds) Integrate(ctx context.Context, _ string, req roundintegration.Request) (roundintegration.Result, error) {
	return roundintegration.Run(ctx, r.forge, req)
}

func TestIntegrationPullStep_TheTitleOfTheWorkflowFollowsTheCountOfMergedPullRequestsAndASyncAddsNone(t *testing.T) {
	t.Parallel()

	const call = `def main(item):
    integration_pull(base = "integration/s1", into = "main", pr = 5, title = "Round s1: {count} merged")
`

	forge := &countForge{title: "Round s1: 0 merged"}

	runOnce := func() {
		h := newHarness(t)
		h.rounds = &titleRounds{forge: forge}
		_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, call), modeOff())
		require.NoError(t, err)
	}

	forge.merge(11, "100")
	runOnce()
	assert.Equal(t, "Round s1: 1 merged", forge.titleNow(), "the run after the first merge counts one")

	forge.merge(12, "101")
	runOnce()
	assert.Equal(t, "Round s1: 2 merged", forge.titleNow(), "the run after the second merge counts two")

	forge.merge(13, "sync/integration/s1/13")
	runOnce()
	assert.Equal(t, "Round s1: 2 merged", forge.titleNow(), "a sync adds no member")
}
