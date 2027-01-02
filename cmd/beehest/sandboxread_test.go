package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/check/shell"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// ownAdapter is an adapter whose CLI makes its own sandbox.
type ownAdapter struct{ launchingAdapter }

func (ownAdapter) Profile() agent.Profile { return agent.Profile{Binary: "own", Sandbox: true} }

// lists sets the sandbox_read paths of the project p of the rig.
func (r *sandboxRig) lists(paths ...string) {
	r.f.agents.projects = map[string]config.Project{"p": {Project: model.Project{Name: "p", Sandbox: model.SandboxOn, SandboxRead: paths}}}
}

// planOf runs a sandboxed step and returns its plan, or nil and the note of a step that did not start.
func (r *sandboxRig) planOf(t *testing.T) (*agent.SandboxPlan, string) {
	t.Helper()

	r.f.spec.Sandbox = nil
	req := request()
	req.Sandbox = &model.Sandbox{}

	got, err := r.f.agents.Run(t.Context(), req)
	require.NoError(t, err)

	return r.f.spec.Sandbox, got.Note
}

// folder makes a folder in the home folder of the rig.
func (r *sandboxRig) folder(t *testing.T, name string) string {
	t.Helper()

	path := filepath.Join(r.home, name)
	require.NoError(t, os.MkdirAll(path, 0o700))

	return path
}

func TestSandboxPlan_EachFolderOfSandboxReadIsNamedByItsPathAndByTheEndOfItsLinks(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)
	sdk, spaced, target := r.folder(t, "sdk"), r.folder(t, "my tools"), r.folder(t, "real")
	link, file := filepath.Join(r.home, "link"), filepath.Join(r.home, "one.txt")
	require.NoError(t, os.Symlink(target, link))
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	chain, loop := filepath.Join(r.home, "chain"), filepath.Join(r.home, "loop")
	require.NoError(t, os.Symlink("middle", chain))
	require.NoError(t, os.Symlink(link, filepath.Join(r.home, "middle")))
	require.NoError(t, os.Symlink(loop, loop))
	below := r.folder(t, "upreal/in")
	require.NoError(t, os.Symlink("upreal", filepath.Join(r.home, "up")))
	r.lists("~/sdk", "~/my tools", "~/chain", "~/one.txt", "~/absent", "~/loop", "~/up/in")

	plan, note := r.planOf(t)

	require.NotNil(t, plan, note)

	want := []string{chain, filepath.Join(shell.RealPath(r.home), "middle"), link}
	for _, folder := range []string{sdk, spaced, target, below} {
		want = append(want, shell.RealPath(folder))
	}

	assert.Subset(t, plan.ReadFolders, want)
	assert.NotContains(t, plan.ReadFolders, file, "a file is no folder")
	assert.NotContains(t, plan.ReadFolders, r.home, "the folder of a file stays closed")
	assert.NotContains(t, plan.ReadFolders, filepath.Join(r.home, "absent"))
	assert.NotContains(t, plan.ReadFolders, loop)
	assert.Contains(t, plan.Read, file, "the sandbox still lists the file")
	assert.NotContains(t, plan.DenyWrite, shell.RealPath(sdk), "a folder outside the work folder is no write path of any agent")
}

func TestSandboxPlan_TheFoldersOfSandboxReadKeepTheOrderOfTheListWithTheListedPathFirst(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)
	first, last := r.folder(t, "first"), filepath.Join(r.home, "last")
	require.NoError(t, os.Symlink(first, last))
	r.lists("~/last", "~/first")

	plan, note := r.planOf(t)

	require.NotNil(t, plan, note)
	require.NotEmpty(t, plan.ReadFolders)
	assert.Equal(t, last, plan.ReadFolders[0], "a message names the first path, which is the listed one")
	assert.Len(t, plan.ReadFolders, len(slices.Compact(slices.Sorted(slices.Values(plan.ReadFolders)))), "each folder is there once")
}

func TestSandboxPlan_ASandboxReadPathInTheWorkFolderIsClosedToWritesAndTheRestIsNot(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)
	work := shell.RealPath(r.work)
	require.NoError(t, os.Mkdir(filepath.Join(work, "inner"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(work, "one.txt"), nil, 0o600))
	require.NoError(t, os.Symlink("inner", filepath.Join(work, "link")))
	r.lists(filepath.Join(r.work, "link"), filepath.Join(r.work, "one.txt"), filepath.Join(r.work, "absent"))

	plan, note := r.planOf(t)

	require.NotNil(t, plan, note)
	assert.Subset(t, plan.DenyWrite, []string{filepath.Join(work, "inner"), filepath.Join(work, "one.txt")})
	assert.Contains(t, plan.DenyWritePatterns, filepath.Join(work, "one.txt"), "the rule of a file has no tail")
	assert.False(t, slices.ContainsFunc(plan.DenyWrite, func(path string) bool { return filepath.Base(path) == "absent" }))
	assert.NotContains(t, plan.DenyWrite, work)
}

func TestSandboxPlan_ASandboxReadFolderThatTheStepWritesInStopsTheStep(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)
	link := filepath.Join(r.home, "link")
	require.NoError(t, os.Symlink(filepath.Dir(r.work), link))

	for _, bad := range []string{r.work, filepath.Dir(r.work), link, agent.StepTemps()} {
		r.lists(bad)

		plan, note := r.planOf(t)

		assert.Nil(t, plan, bad)
		assert.Contains(t, note, "where a step writes", bad)
		assert.Contains(t, note, "List only the folders in it that the step reads.", bad)
	}
}

func TestSandboxPlan_ASandboxReadFolderThatIsTheWorktreeOrHoldsItsOutputFileOrItsGitFolderStopsTheStep(t *testing.T) {
	t.Parallel()

	r := newFolderRig(t)
	r.f.agents.clones = worktree.CloneLock{Repos: filepath.Join(t.TempDir(), "clones")} // the work folder lies outside the clones, as in a run
	main, outputs := filepath.Join(filepath.Dir(r.work), "main"), r.folder(t, "outputs")
	require.NoError(t, os.Mkdir(main, 0o700))
	runGit(t, main, "init", "-q", "-b", "main")
	commitIn(t, main, "start")
	runGit(t, main, "worktree", "add", "-q", "--detach", r.work, "HEAD")

	req := request()
	req.Sandbox, req.Outputs, req.OutputFile = &model.Sandbox{}, []string{"subject"}, filepath.Join(outputs, "out.json")

	for _, bad := range []string{outputs, main, r.work} {
		r.lists(bad)

		got, err := r.f.agents.Run(t.Context(), req)

		require.NoError(t, err)
		assert.Nil(t, r.f.spec.Sandbox, bad)
		assert.Contains(t, got.Note, "The project lists the sandbox_read path "+bad, bad)
		assert.Contains(t, got.Note, "where a step writes", bad)
	}
}

func TestSandboxPlan_ASandboxReadPathThroughALinkOfTheWorkFolderThatLeadsOutOfItStopsTheStep(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)
	target := r.folder(t, "sdk/bin")
	inWork, toWork, alias := filepath.Join(r.work, "link"), filepath.Join(r.home, "chain"), filepath.Join(r.home, "alias")
	require.NoError(t, os.Symlink(filepath.Dir(r.work), alias))
	require.NoError(t, os.Symlink(filepath.Dir(target), inWork))
	require.NoError(t, os.Symlink(inWork, toWork))

	otherName := filepath.Join(alias, filepath.Base(r.work), "link")
	for bad, next := range map[string]string{inWork: filepath.Dir(target), toWork: filepath.Dir(target), otherName: filepath.Dir(target), filepath.Join(inWork, "bin"): target} {
		r.lists(bad)

		plan, note := r.planOf(t)

		assert.Nil(t, plan, bad)
		assert.Contains(t, note, "goes through a link in the work folder to "+shell.RealPath(next), bad)
		assert.Contains(t, note, "List "+shell.RealPath(next)+".", bad)
	}
}

func TestSandboxPlan_ASandboxReadFolderWithAGlobCharacterStopsTheStepAndNamesTheNextStep(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)
	bad := r.folder(t, "to[o]ls")
	r.lists(bad)

	plan, note := r.planOf(t)

	assert.Nil(t, plan)
	assert.Contains(t, note, "The sandbox_read folder "+bad+" holds a glob character, [")
	assert.Contains(t, note, "Move the folder to a path with no glob character.")
}

func TestSandboxOverlap_APathAndAProtectedPathMeetByNameOrByTheEndOfALinkInBothDirections(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	at := func(name string) string { return filepath.Join(root, name) }
	require.NoError(t, os.MkdirAll(at("vault/in"), 0o700))
	require.NoError(t, os.MkdirAll(at("holder/key"), 0o700))
	require.NoError(t, os.Mkdir(at("away"), 0o700))

	for link, target := range map[string]string{"vault/out": "away", "holder/link": "away", "toVault": "vault/in", "toHolder": "holder"} {
		require.NoError(t, os.Symlink(at(target), at(link)))
	}

	for name, row := range map[string]struct {
		path, protected string
		meet            bool
	}{
		"a link in the protected folder that leads out of it": {"vault/out", "vault", true},
		"a folder that holds a protected link":                {"holder", "holder/link", true},
		"a link into the protected folder":                    {"toVault", "vault", true},
		"a link to a folder that holds the protected one":     {"toHolder", "holder/key", true},
		"a folder beside the protected folder":                {"away", "vault", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			want := ""
			if row.meet {
				want = at(row.protected)
			}

			assert.Equal(t, want, overlap(at(row.path), []string{at("absent"), at(row.protected)}))
		})
	}
}

func TestSandboxPlan_ASandboxReadFolderThatHoldsOrLeadsToALoginStopsTheStep(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)
	holder := r.folder(t, "holder")
	require.NoError(t, os.Symlink(r.folder(t, ".ssh"), filepath.Join(r.home, "link")))
	require.NoError(t, os.Symlink(r.home, filepath.Join(r.work, "home")))
	require.NoError(t, os.Symlink(r.folder(t, "sdk"), filepath.Join(r.home, ".ssh", "sdk")))
	require.NoError(t, os.Symlink(filepath.Join(r.home, ".ssh", "sdk"), filepath.Join(r.home, "through")))

	r.f.agents.runners = append(r.f.agents.runners, model.Runner{Name: "other", Agent: "fake", ConfigDir: r.folder(t, "holder/login")})

	for _, bad := range []string{holder, filepath.Join(r.home, "link"), filepath.Join(r.work, "home"), filepath.Join(r.home, "through")} {
		r.lists(bad)

		plan, note := r.planOf(t)

		assert.Nil(t, plan, bad)
		assert.Contains(t, note, "The project lists the sandbox_read path "+bad, bad)
	}
}
