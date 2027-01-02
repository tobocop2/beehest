package flow

import (
	"errors"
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

// fromBaseNames makes the trees answer that the names came with the base, and records each question.
func (r *agentRig) fromBaseNames(names []string, err error) *[]string {
	asked := &[]string{}
	r.h.trees.fromBase = func(base, start, head string, _ []string) ([]string, error) {
		*asked = append(*asked, base+" "+start+" "+head)

		return names, err
	}

	return asked
}

func TestAgentStep_AllowPathsAcceptsAFileThatCameWithTheBase(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.commits(t, "papers/a.md", "src/lib.go")
	asked := rig.fromBaseNames([]string{"src/lib.go"}, nil)

	_, err := rig.run(t, agentFlow(`allow_paths = ["papers/**"], `), "x")

	require.NoError(t, err)
	assert.Equal(t, []string{" " + rig.head + " " + rig.tip(t)}, *asked, "the base of the project, the commit at the start and the head")
}

func TestAgentStep_AllowPathsStillRefusesAFileOfTheAgentBesideAFileOfTheBase(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.commits(t, "src/lib.go", "src/agent.go")
	rig.fromBaseNames([]string{"src/lib.go"}, nil)

	_, err := rig.run(t, agentFlow(`allow_paths = ["papers/**"], `), "x")

	require.ErrorContains(t, err, "the agent changed 1 path(s) outside allow_paths [papers/**]: src/agent.go")
	assert.NotContains(t, err.Error(), "src/lib.go")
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
	rig.fromBaseNames([]string{"lib.go"}, nil)

	_, err := rig.run(t, agentFlow(`allow_paths = ["papers/**"], `), "x")

	require.ErrorContains(t, err, "outside allow_paths [papers/**]: lib.go")
}

func TestAgentStep_AllowPathsRefusesACommitWhoseFileIsBackInTheFolder(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.agentRuns(func() {
		rig.put(filepath.Join(rig.dir, "lib.go"), "agent")
		gitIn(t, rig.dir, "add", "lib.go")
		gitIn(t, rig.dir, "commit", "-q", "-m", "work")
		gitIn(t, rig.dir, "rm", "-q", "lib.go")
	})

	_, err := rig.run(t, agentFlow(`allow_paths = ["papers/**"], `), "x")

	require.ErrorContains(t, err, "outside allow_paths [papers/**]: lib.go")
}

func TestAgentStep_AllowPathsKeepsTheRefusalAndSaysWhyWhenTheBaseCannotBeCompared(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.commits(t, "src/lib.go")
	rig.h.trees.fromBase = func(string, string, string, []string) ([]string, error) { return nil, errNoCompare }

	_, err := rig.run(t, agentFlow(`allow_paths = ["papers/**"], `), "x")

	require.ErrorContains(t, err, "outside allow_paths [papers/**]: src/lib.go. beehest could not compare them with the base, so the list can hold files that came with the base: "+errNoCompare.Error())
}

func TestAgentStep_AllowPathsAsksNothingAboutTheBaseWhenTheAgentMadeNoCommitOutsideTheGlobs(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.writesIn("src/lib.go")
	asked := rig.fromBaseNames([]string{"src/lib.go"}, nil)

	_, err := rig.run(t, agentFlow(`allow_paths = ["papers/**"], `), "x")

	require.ErrorContains(t, err, "src/lib.go")
	assert.Empty(t, *asked)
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
