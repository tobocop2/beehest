package flow

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// errNoCompare is the failure of a fake comparison with the base.
var errNoCompare = errors.New("the base cannot be read")

// commits makes the fake agent commit the files in the item folder.
func (r *agentRig) commits(t *testing.T, names ...string) {
	t.Helper()
	r.agentRuns(func() {
		for _, name := range names {
			r.put(filepath.Join(r.dir, name), "x")
			gitIn(t, r.dir, "add", name)
		}

		gitIn(t, r.dir, "commit", "-q", "-m", "work")
	})
}

func TestAgentStep_AllowPathsReadsTheCommittedPathsFromTheEngine(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.commits(t, "papers/a.md", "src/lib.go")

	var asked []string

	rig.h.trees.committed = func(_ []string, start, head string) ([]string, error) {
		asked = []string{start, head}

		return []string{"papers/a.md"}, nil
	}

	_, err := rig.run(t, agentFlow(`allow_paths = ["papers/**"], `), "x")

	require.NoError(t, err, "src/lib.go came with the base")
	assert.Equal(t, []string{rig.head, rig.tip(t)}, asked, "the commit at the start and the head")
}

func TestAgentStep_AllowPathsRefusesACommittedPathThatTheFolderDoesNotShow(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.commits(t, "papers/a.md")
	rig.h.trees.committed = func([]string, string, string) ([]string, error) { return []string{"lib.go"}, nil }

	_, err := rig.run(t, agentFlow(`allow_paths = ["papers/**"], `), "x")

	require.ErrorContains(t, err, "the agent changed 1 path(s) outside allow_paths [papers/**]: lib.go. If the item and its base both changed one of them, merge the base into the branch of the item by hand, then run the item again")
}

func TestAgentStep_AllowPathsRefusesAFileOfTheBaseThatTheAgentChangedInTheFolder(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.agentRuns(func() {
		rig.put(filepath.Join(rig.dir, "lib.go"), "base")
		gitIn(t, rig.dir, "add", "lib.go")
		gitIn(t, rig.dir, "commit", "-q", "-m", "the base")
		rig.put(filepath.Join(rig.dir, "lib.go"), "agent")
	})
	rig.h.trees.committed = func([]string, string, string) ([]string, error) { return nil, nil }

	_, err := rig.run(t, agentFlow(`allow_paths = ["papers/**"], `), "x")

	require.ErrorContains(t, err, "outside allow_paths [papers/**]: lib.go")
}

func TestAgentStep_AllowPathsFailsWhenTheCommitsCannotBeCompared(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.commits(t, "papers/a.md")
	rig.h.trees.committed = func([]string, string, string) ([]string, error) { return nil, errNoCompare }

	_, err := rig.run(t, agentFlow(`allow_paths = ["papers/**"], `), "x")

	require.ErrorIs(t, err, errNoCompare)
	require.ErrorContains(t, err, "list the paths that the commits of the agent changed")
}

func TestAgentStep_AllowPathsRefusesAnEngineCommitThatHoldsAnotherPath(t *testing.T) {
	t.Parallel()

	rig := commitRig(t)
	rig.writes(map[string]string{"papers/a.md": "one"}, goodOutput)

	var asked []string

	rig.h.trees.committed = func(_ []string, start, head string) ([]string, error) {
		asked = []string{start, head}

		return []string{"lib.go", "papers/a.md"}, nil
	}

	_, err := rig.run(t, commitFlow(`allow_paths = ["papers/**"], `), "Write to {{ .output_file }}\n")

	require.ErrorContains(t, err, "check the commit that the engine made for the step: the agent changed 1 path(s) outside allow_paths [papers/**]: lib.go")
	assert.Equal(t, []string{rig.head, rig.tip(t)}, asked, "the commit at the start and the commit of the engine")
	assert.Empty(t, rig.h.commands.ran(), "no step reads the refused head")
}

func TestEngineCommit_ARefusedCommitThatNoRecordFollowedIsRefusedAgain(t *testing.T) {
	t.Parallel()

	a, dir := rewriteArgs(t)
	anchor := gitIn(t, dir, "rev-parse", "HEAD")
	a.start, a.scope = startMark{Head: anchor}, scopeOf(t, "a.txt")
	a.committed = func(context.Context, string, string) ([]string, error) { return []string{"lib.go"}, nil }
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one"), 0o600))

	outputs := map[string]any{commitSubjectField: "add", "head_sha": anchor}

	_, err := a.commitStep(t.Context(), outputs)
	require.ErrorContains(t, err, "outside allow_paths [a.txt]: lib.go")

	made := gitIn(t, dir, "rev-parse", "HEAD")
	require.NotEqual(t, anchor, made)

	_, err = a.commitStep(t.Context(), outputs)
	require.ErrorContains(t, err, "outside allow_paths [a.txt]: lib.go")
	assert.Equal(t, made, gitIn(t, dir, "rev-parse", "HEAD"), "the second try finds the commit and makes no other")
}

func TestAgentStep_AllowPathsComparesNoCommitWhenTheAgentMadeNone(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.writesIn("papers/a.md")
	rig.h.trees.committed = func([]string, string, string) ([]string, error) { return nil, errNoCompare }

	_, err := rig.run(t, agentFlow(`allow_paths = ["papers/**"], `), "x")

	require.NoError(t, err)
}

func TestScript_TheOwnBaseIsTheOneOfTheRoundThenOfTheRunThenOfTheProject(t *testing.T) {
	t.Parallel()

	engine := &Engine{deps: Deps{Facts: func(string) model.Project { return model.Project{BaseBranch: "main"} }}}

	for want, in := range map[string]ItemInput{
		"integration/r1": {Item: model.RoundItem("integration/r1"), Base: "feature"},
		"feature":        {Item: testItem, Base: "feature"},
		"main":           {Item: testItem},
	} {
		assert.Equal(t, want, (&script{e: engine, in: in}).ownBase())
	}
}
