package flow

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// headsTip is the commit of the branch of the test item in branchHeads.
const headsTip = "0123456789abcdef0123456789abcdef01234567"

func TestClaimStop_ABranchStopNamesTheCommitAndNoCommandAndNoFolder(t *testing.T) {
	t.Parallel()

	for name, withTree := range map[string]bool{"no_worktree": false, "a_worktree_of_the_item": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newBranchRig(t)
			if withTree {
				rig.addWorktree(t)
			}

			result, err := rig.engine.RunFile(testItem, testProject, rig.file, modeOff())
			require.NoError(t, err)
			require.Empty(t, *rig.failed, "the branch is read")
			require.NotNil(t, result.Stopped)

			reason := result.Stopped.Output
			assert.Equal(t, 13, result.Stopped.RC)
			assert.Contains(t, reason, "the branch '"+testItem+"' in the repository that the run pushes to holds commits")
			assert.Contains(t, reason, "The last one is "+rig.tip+".")

			for _, absent := range []string{"git ", "beehest run", "&&", "mv ", rig.lanes.Clones.Repos, filepath.Dir(rig.lanes.Clones.Repos), "the owner's tree", "the forge", "the remote"} {
				assert.NotContains(t, reason, absent)
			}
		})
	}
}

func TestClaimStop_WhatABranchStopSaysKeepsTheCommitsAndFreesTheItem(t *testing.T) {
	t.Parallel()

	rig := newBranchRig(t)

	first, err := rig.engine.RunFile(testItem, testProject, rig.file, modeOff())
	require.NoError(t, err)
	require.NotNil(t, first.Stopped)

	named := regexp.MustCompile(`The last one is ([0-9a-f]{40})\.`).FindStringSubmatch(first.Stopped.Output)
	require.Len(t, named, 2, "the stop names the commit: %s", first.Stopped.Output)

	// The owner works in a new clone of their own.
	own := filepath.Join(t.TempDir(), "own")
	runGit(t, "", "clone", "-q", rig.remote, own)
	runGit(t, own, "push", "-q", "origin", named[1]+":refs/heads/kept-by-the-owner")
	runGit(t, own, "push", "-q", "origin", ":refs/heads/"+testItem)

	second, err := rig.engine.RunFile(testItem, testProject, rig.file, modeOff())
	require.NoError(t, err)
	assert.Nil(t, second.Stopped, "the next run of the item is not stopped")
	assert.Equal(t, rig.tip, runGit(t, rig.remote, "rev-parse", "refs/heads/kept-by-the-owner"), "the commits stay on the remote")
}

func TestClaimStop_ABranchStopNamesThePullRequestOnlyWhenItStandsOnTheBranch(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		head  string
		draft bool
		start string
		names bool
	}{
		"a_draft_on_the_branch":              {head: headsTip, draft: true, start: "False|DRAFT|8|STOP: the branch", names: true},
		"a_ready_request_on_the_branch":      {head: headsTip, start: "False|BRANCH|13|STOP: the branch", names: true},
		"a_request_that_only_names_the_item": {head: "fedcba", start: "False|BRANCH|13|STOP: the branch"},
	} {
		got := branchRun(t, pullFake(func(f *model.PullFacts) { f.Draft, f.Head = tc.draft, tc.head }), `name = "a", `+ownerLogins, nil)

		assert.True(t, strings.HasPrefix(got.line, tc.start), "%s: %s", name, got.line)
		assert.Equal(t, tc.names, strings.Contains(got.line, "#7 is open on it."), "%s: %s", name, got.line)
		assert.Equal(t, tc.names, strings.Contains(got.line, "Then close #7, delete the branch"), "%s: %s", name, got.line)
	}
}

func TestClaimStop_ADraftIsNoStopOnlyWhenItStandsOnTheBranchThatTheRunStartsWith(t *testing.T) {
	t.Parallel()

	held := func(f *fakeTrees) { f.held = true }
	draft := func(head string) *readsFake {
		return pullFake(func(f *model.PullFacts) { f.Draft, f.Head = true, head })
	}

	assert.Equal(t, clearLine, branchRun(t, draft(headsTip), `name = "a", `+ownerLogins, held).line)

	other := branchRun(t, draft("fedcba"), `name = "a", `+ownerLogins, held).line
	assert.True(t, strings.HasPrefix(other, "False|DRAFT|8|STOP: #7 is a DRAFT."), "a draft that only names the item still stops: %s", other)
}
