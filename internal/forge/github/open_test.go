package github_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

func TestCreatePR_OpensADraftAndReadsTheNumberFromTheAddress(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, "https://github.com/"+repo+"/pull/42\n")
	req := model.NewPull{Head: "bb-1", Base: "round-1", Title: "--admin title", Body: "line one\nline two"}

	number, err := f.CreatePR(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, 42, number)
	assert.Equal(t, [][]string{{"pr", "create", "--draft", "--repo", repo, "--head", "bb-1", "--base", "round-1", "--title", "--admin title", "--body", "line one\nline two"}}, run.Calls)

	down, _ := failing(t, "HTTP 502")
	_, err = down.CreatePR(context.Background(), req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot open a draft pull request for branch bb-1 into round-1")

	odd, _ := fixed(t, "created\n")
	_, err = odd.CreatePR(context.Background(), req)
	require.Error(t, err)

	huge, _ := fixed(t, "https://github.com/"+repo+"/pull/99999999999999999999\n")
	_, err = huge.CreatePR(context.Background(), req)
	require.Error(t, err)
}

func TestCreatePR_TheAdviceToPushFollowsTheBranchReadAndNeverTheTextOfGh(t *testing.T) {
	t.Parallel()

	const (
		noCommits     = "pull request create failed: GraphQL: No commits between integration/r3 and integration/s2 (createPullRequest)"
		noBranch      = "pull request create failed: GraphQL: Head sha can't be blank, Head ref must be a branch (createPullRequest)"
		gateway       = "HTTP 502: Bad Gateway"
		workflowToken = "refusing to allow an OAuth App to create or update workflow `.github/workflows/x.yml` without `workflow` scope"
		ref           = "repos/" + repo + "/git/ref/heads/integration/s2"
	)

	cases := map[string]struct {
		stderr, branch string
		advice         bool
	}{
		"branch_gone":                        {noBranch, "gone", true},
		"branch_gone_with_the_other_text":    {noCommits, "gone", true},
		"no_commits_on_the_remote":           {noCommits, "present", false},
		"missing_branch_text_but_on_remote":  {noBranch, "present", false},
		"gateway_failure_on_the_remote":      {gateway, "present", false},
		"gateway_failure_and_unreadable_ref": {gateway, "unreadable", false},
		"token_cannot_change_workflows":      {workflowToken, "present", false},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := proctest.Always(model.CommandResult{ExitCode: 1, Stderr: "unplanned call"})
			run.PlanFail(c.stderr, "pr", "create")

			switch c.branch {
			case "present":
				run.Plan(`{"object":{"sha":"`+strings.Repeat("b", 40)+`"}}`, ref)
			case "gone":
				run.PlanFail("gh: Not Found (HTTP 404)", ref)
				run.Plan(repo+"\n", "repos/"+repo)
			default:
				run.PlanFail("gh: Bad Gateway (HTTP 502)", ref)
			}

			_, err := newForge(t, repo, run).CreatePR(context.Background(), model.NewPull{Head: "integration/s2", Base: "integration/r3", Title: "t", Body: "b"})

			var refusal *forge.Error

			require.ErrorAs(t, err, &refusal)
			assert.Equal(t, forge.CodeRefused, refusal.Code)
			assert.Equal(t, "gh: "+strings.Split(c.stderr, "\n")[0], refusal.Detail, "the reason of gh stays")
			assert.Contains(t, err.Error(), "cannot open a draft pull request for branch integration/s2 into integration/r3")
			assert.Equal(t, c.advice, strings.Contains(err.Error(), "Push the branch first"))
			assert.Equal(t, c.stderr == workflowToken, errors.Is(err, forge.ErrWorkflowPermission))
		})
	}
}

func TestLinkStack_LinksTheChildOnTopOfTheParentByAddress(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, "")
	pulls := []string{"https://github.com/" + repo + "/pull/3", "https://github.com/" + repo + "/pull/4"}

	require.NoError(t, f.LinkStack(context.Background(), 3, 4, ""))
	assert.Equal(t, [][]string{append([]string{"stack", "link"}, pulls...)}, run.Calls, "no base means no --base flag")

	down, _ := failing(t, "HTTP 502")
	err := down.LinkStack(context.Background(), 3, 4, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot link pull request 4 into the stack of pull request 3")
}

func TestLinkStack_ABaseGoesToGhAsTheBaseOfTheBottom(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, "")

	require.NoError(t, f.LinkStack(context.Background(), 3, 4, "round-1"))
	assert.Equal(t, [][]string{{"stack", "link", "--base", "round-1", "https://github.com/" + repo + "/pull/3", "https://github.com/" + repo + "/pull/4"}}, run.Calls)
}

func TestUnstack_RemovesTheStackByItsNumber(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, graph(t, fields{"stack": fields{"number": 7}}))

	require.NoError(t, f.Unstack(context.Background(), 3))
	assert.Equal(t, []string{"stack", "unstack", "7"}, run.Calls[len(run.Calls)-1])
}

func TestUnstack_Refusals(t *testing.T) {
	t.Parallel()

	for name, pull := range map[string]fields{"no_stack": {"stack": nil}, "stack_number_zero": {"stack": fields{"number": 0}}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, run := fixed(t, graph(t, pull))
			err := f.Unstack(context.Background(), 3)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "cannot unstack pull request 3: it is in no stack")
			assert.False(t, run.Called("stack", "unstack"))
		})
	}

	down, _ := failing(t, "HTTP 502")
	require.Error(t, down.Unstack(context.Background(), 3))

	f, run := fixed(t, graph(t, fields{"stack": fields{"number": 7}}))
	run.PlanFail("no", "stack", "unstack")
	err := f.Unstack(context.Background(), 3)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot unstack pull request 3")
}

const prAddress = "https://github.com/" + repo + "/pull/42\n"

func TestCreatePR_ALabelGoesToTheSameCreateCallAndAnExistingLabelIsNotCreatedAgain(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan(toJSON(t, []fields{{"name": "Made-By-Beehest"}}), "label", "list")
	run.Plan(prAddress, "pr", "create")
	f := newForge(t, repo, run)

	number, err := f.CreatePR(context.Background(), model.NewPull{Head: "bb-1", Base: "round-1", Title: "t", Body: "b", Label: "made-by-beehest"})
	require.NoError(t, err)
	assert.Equal(t, 42, number)
	assert.Equal(t, [][]string{
		{"label", "list", "--repo", repo, "--search", "made-by-beehest", "--json", "name", "--limit", "100"},
		{"pr", "create", "--draft", "--repo", repo, "--head", "bb-1", "--base", "round-1", "--title", "t", "--body", "b", "--label", "made-by-beehest"},
	}, run.Calls, "one create call carries the label, and no second write adds it")
}

func TestCreatePR_ARepositoryWithoutTheLabelGetsItBeforeThePullRequest(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan("", "label", "list")
	run.Plan("", "label", "create")
	run.Plan(prAddress, "pr", "create")
	f := newForge(t, repo, run)

	_, err := f.CreatePR(context.Background(), model.NewPull{Head: "bb-1", Base: "round-1", Label: "made-by-beehest"})
	require.NoError(t, err)
	require.Len(t, run.Calls, 3)
	assert.Equal(t, []string{"label", "create", "made-by-beehest", "--repo", repo}, run.Calls[1])
	assert.Equal(t, "pr", run.Calls[2][0])
}

func TestCreatePR_AFailedLabelStepOpensNoPullRequest(t *testing.T) {
	t.Parallel()

	req := model.NewPull{Head: "bb-1", Base: "round-1", Label: "made-by-beehest"}

	listDown := &proctest.Scripted{}
	listDown.Plan(prAddress, "pr", "create")
	_, err := newForge(t, repo, listDown).CreatePR(context.Background(), req)
	require.Error(t, err, "a list that fails is not read as a repository with no label")
	assert.Contains(t, err.Error(), "cannot list the labels of "+repo)
	assert.Len(t, listDown.Calls, 1)

	odd := &proctest.Scripted{}
	odd.Plan("not json", "label", "list")
	_, err = newForge(t, repo, odd).CreatePR(context.Background(), req)
	require.Error(t, err)
	assert.Len(t, odd.Calls, 1)

	createDown := &proctest.Scripted{}
	createDown.Plan("", "label", "list")
	_, err = newForge(t, repo, createDown).CreatePR(context.Background(), req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `cannot create the label "made-by-beehest"`)
	assert.Contains(t, err.Error(), "Run `gh label create --repo "+repo+" -- made-by-beehest` with a login that can make labels")
	assert.Len(t, createDown.Calls, 3, "the list is read again after a failed create")
}

func TestCreatePR_ASimilarLabelIsNotTheLabel(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan(toJSON(t, []fields{{"name": "made-by-beehest-old"}}), "label", "list")
	run.Plan("", "label", "create")
	run.Plan(prAddress, "pr", "create")

	_, err := newForge(t, repo, run).CreatePR(context.Background(), model.NewPull{Head: "bb-1", Base: "round-1", Label: "made-by-beehest"})
	require.NoError(t, err)
	assert.True(t, run.Called("label", "create", "made-by-beehest"))
}

// sharedLabels is the gh of a repository that two runs use at once. As gh does, it prints nothing for a search with no match, and refuses to create a label
// that exists. The first list of each run waits for that of the other, so both find no label and both create it.
type sharedLabels struct {
	mu      sync.Mutex
	arrived sync.WaitGroup
	lists   int
	creates int
	made    bool
}

func (s *sharedLabels) Run(_ context.Context, args []string) model.CommandResult {
	switch {
	case args[0] == "pr":
		return model.CommandResult{Stdout: prAddress}
	case args[1] == "list":
		s.mu.Lock()
		s.lists++
		first, made := s.lists <= 2, s.made
		s.mu.Unlock()

		if first {
			s.arrived.Done()
			s.arrived.Wait()
		}

		if !made {
			return model.CommandResult{}
		}

		return model.CommandResult{Stdout: `[{"name":"made-by-beehest"}]`}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.creates++
	if s.made {
		return model.CommandResult{ExitCode: 1, Stderr: "label already exists"}
	}

	s.made = true

	return model.CommandResult{}
}

func TestCreatePR_TwoRunsThatCreateTheLabelAtOnceBothOpenTheirPullRequest(t *testing.T) {
	t.Parallel()

	gh := &sharedLabels{}
	gh.arrived.Add(2)
	f := newForge(t, repo, gh)
	errs := make(chan error, 2)

	for _, head := range []string{"bb-1", "bb-2"} {
		go func() {
			_, err := f.CreatePR(context.Background(), model.NewPull{Head: head, Base: "main", Label: "made-by-beehest"})
			errs <- err
		}()
	}

	require.NoError(t, <-errs)
	require.NoError(t, <-errs)
	assert.Equal(t, 2, gh.creates, "both runs found no label and created it")
}

func TestClosePR_ClosesWithTheCommentAsOneArgument(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, "")

	require.NoError(t, f.ClosePR(context.Background(), 690, "--admin replaced"))
	assert.Equal(t, [][]string{{"pr", "close", "690", "--repo", repo, "--comment", "--admin replaced"}}, run.Calls)

	down, _ := failing(t, "HTTP 502")
	err := down.ClosePR(context.Background(), 690, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot close pull request 690")
}
