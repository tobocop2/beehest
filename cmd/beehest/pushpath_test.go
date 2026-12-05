package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
)

func TestPulls_TheHeadCopyRunsTheProgramThatNamesTheEnforcerOfTheProject(t *testing.T) {
	t.Parallel()

	rig := newPushRig(t)
	pushes := pushing(rig.pulls)
	pushes.Enforcer = func(string) (string, error) { return "no-such-enforcer", nil }

	// The program of the copy asks its enforcer by name, so a name that no enforcer has stops the copy before git serves a commit.
	err := pushes.Push(t.Context(), "p", pushItem, pushItem, rig.head, "")

	require.ErrorContains(t, err, `sandbox_enforcer names "no-such-enforcer"`)
	require.ErrorContains(t, err, "The copy of the head did not start")
	assert.Empty(t, gitOut(t, rig.remote, "branch", "--list", pushItem), "the remote has no branch of the item")

	// Control: the enforcer of this machine runs the same push.
	require.NoError(t, pushing(rig.pulls).Push(t.Context(), "p", pushItem, pushItem, rig.head, ""))
	assert.Equal(t, rig.head, rig.remoteHead(t))
}

func TestPulls_ThePushOfAProjectWithCredentialsRunsGitInThePushRepositoryEvenWhenAGitFileInItNamesAnotherOne(t *testing.T) {
	t.Parallel()

	base := evaluated(t, t.TempDir())
	dir, decoy := filepath.Join(base, "push.git"), filepath.Join(base, "decoy.git")
	runGit(t, base, "init", "-q", "--bare", dir)
	runGit(t, base, "init", "-q", "--bare", decoy)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+decoy+"\n"), 0o600))

	// Control: git with no GIT_DIR follows the file, so only the writer environment keeps the call in the push repository.
	control := gitDirFound(t, dir)
	require.Equal(t, decoy, control, "control: discovery in the folder finds the repository that the file names")

	project := model.Project{Name: "p", Credentials: map[model.Role]model.Credential{model.RoleWriter: {}}}
	pushes := pulls{
		projects: map[string]config.Project{"p": {Project: project}},
		writers:  &writers{byProject: map[string]writerRole{"p": {token: writerToken}}, env: map[string]string{"PATH": testPath}},
	}

	got := pushWriterOf(pushes)("p", dir, "https://github.com/o/r.git").Run(t.Context(), []string{"rev-parse", "--absolute-git-dir"})

	require.Zero(t, got.ExitCode, got.Stderr)
	assert.Equal(t, dir, strings.TrimSpace(got.Stdout))
}

// gitDirFound returns the git folder that git finds from dir with no GIT_DIR set.
func gitDirFound(t *testing.T, dir string) string {
	t.Helper()

	return gitOut(t, dir, "rev-parse", "--absolute-git-dir")
}

func TestWorktrees_ReviewCheckoutOfAProjectWithNoRepositoryIsAWorktreeOfItsPlainGitFolder(t *testing.T) {
	t.Parallel()

	r := newFolderRig(t)
	plain := repoWithCommit(t)
	r.f.agents.trees = treeAt(plain)

	var seen, head string

	inner := r.f.agents.run
	r.f.agents.run = func(ctx context.Context, spec agent.Spec) agent.Result {
		out, err := exec.CommandContext(ctx, "git", "-C", spec.Dir, "rev-parse", "HEAD").Output() //nolint:gosec // a test runs git on its own temporary folder
		require.NoError(t, err)

		seen, head = spec.Dir, strings.TrimSpace(string(out))

		return inner(ctx, spec)
	}

	req := request()
	req.NoEdits = true

	// A project with a repository pins git to the clones of the engine, and no clone holds this folder.
	_, err := r.f.agents.Run(t.Context(), req)
	require.ErrorContains(t, err, gitexec.ErrUnknownRepository.Error(), "control: the pinned git refuses a folder that no clone holds")

	r.f.agents.projects = plainProject()
	_, err = r.f.agents.Run(t.Context(), req)

	require.NoError(t, err)
	assert.NotEqual(t, plain, seen, "the step runs in a checkout, not in the plain folder")
	assert.Equal(t, gitOut(t, plain, "rev-parse", "HEAD"), head, "the checkout is at the head of the plain folder")
	assert.NoDirExists(t, seen, "the checkout is discarded when the step ends")
}

func TestPulls_TwoPushesOfOneProjectCopyTheirHeadsOneAfterTheOther(t *testing.T) {
	t.Parallel()

	rig := newPushRig(t)
	log := filepath.Join(t.TempDir(), "copies")
	program := filepath.Join(t.TempDir(), "upload-pack")
	// The program logs when its copy starts, waits until the log holds a second start (at most two seconds), then copies and logs the end.
	// Two copies that run together both see the second start at once; copies that the lock keeps apart leave the first to wait out the bound.
	script := "#!/bin/sh\necho \"start $$\" >> " + log + "\nn=0\nwhile [ \"$(wc -l < " + log + ")\" -lt 2 ] && [ $n -lt 20 ]; do sleep 0.1; n=$((n+1)); done\ngit -c uploadpack.allowAnySHA1InWant=true upload-pack \"$@\"\nrc=$?\necho \"end $$\" >> " + log + "\nexit $rc\n"
	require.NoError(t, exectest.Write(program, script))

	pushes := pushing(rig.pulls)
	pushes.Enforcer = func(string) (string, error) { return "fake", nil }
	pushes.Program = func(string, string) (string, error) { return program, nil }

	// Each push copies a head of its own: git skips the program for a head that the push repository holds already.
	// The second head is a root commit, so neither head holds the other, whichever copy runs first.
	empty := gitOut(t, rig.tree, "hash-object", "-t", "tree", "-w", "--stdin")
	other := gitOut(t, rig.tree, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit-tree", "-m", "other", empty)
	heads := map[string]string{"first": rig.head, "second": other}
	branches := []string{"first", "second"}
	errs := make([]error, len(branches))

	var wg sync.WaitGroup

	for i, branch := range branches {
		wg.Go(func() { errs[i] = pushes.Push(t.Context(), "p", pushItem, branch, heads[branch], "") })
	}

	wg.Wait()

	require.NoError(t, errs[0])
	require.NoError(t, errs[1])

	data, err := os.ReadFile(log) //nolint:gosec // a file of this test
	require.NoError(t, err)

	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	require.Len(t, lines, 4, "each push ran its copy once")

	for i := 0; i < len(lines); i += 2 {
		start, id, _ := strings.Cut(lines[i], " ")
		assert.Equal(t, "start", start)
		assert.Equal(t, "end "+id, lines[i+1], "the copy that started last ended before another one started")
	}

	for _, branch := range branches {
		assert.Equal(t, heads[branch], gitOut(t, rig.remote, "rev-parse", "refs/heads/"+branch), "the remote holds the head on %s", branch)
	}
}
