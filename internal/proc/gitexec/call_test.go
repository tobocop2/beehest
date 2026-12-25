package gitexec

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

// callRig is a call over plain files: a clone with the record of one worktree, and a git that prints "ran" and ends with the exit code 1.
type callRig struct {
	call   call
	root   string
	tree   string
	record string
}

func newCallRig(t *testing.T) callRig {
	t.Helper()

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	clone, tree, bin := filepath.Join(root, "clone"), filepath.Join(root, "trees", "item"), filepath.Join(root, "bin")
	record := filepath.Join(clone, dotGit, records, "item")

	for _, dir := range []string{record, tree, bin} {
		require.NoError(t, os.MkdirAll(dir, 0o700))
	}

	require.NoError(t, os.WriteFile(filepath.Join(record, gitdirRef), []byte(filepath.Join(tree, dotGit)+"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(tree, dotGit), []byte("gitdir: "+record+"\n"), 0o600))
	require.NoError(t, exectest.Write(filepath.Join(bin, "git"), "#!/bin/sh\necho ran\nexit 1\n"))

	return callRig{call: call{git: proc.ExecRunner{Binary: filepath.Join(bin, "git"), Dir: clone}, clone: clone}, root: root, tree: tree, record: record}
}

// readOnly takes the write permission from dir until the test ends.
func readOnly(t *testing.T, dir string) {
	t.Helper()

	require.NoError(t, exectest.ChmodFolder(dir, 0o500))
	t.Cleanup(func() { require.NoError(t, exectest.ChmodFolder(dir, 0o700)) })
}

func TestDo_GitRunsACommandInWhichTheEngineHasNoPart(t *testing.T) {
	t.Parallel()

	r := newCallRig(t)

	for name, args := range map[string][]string{
		"another command":                         {"worktree", "list"},
		"an add that names no absolute path":      {"worktree", "add", "item"},
		"a remove in a folder that is missing":    {"worktree", "remove", filepath.Join(r.root, "none", "item")},
		"a remove of a folder that is missing":    {"worktree", "remove", filepath.Join(r.root, "none")},
		"a remove of a folder that git left full": {"worktree", "remove", r.tree},
	} {
		out := r.call.do(t.Context(), args)
		require.NoError(t, out.SetupErr, name)
		assert.Equal(t, "ran\n", out.Stdout, name)
		assert.Equal(t, 1, out.ExitCode, name)
	}

	assert.DirExists(t, r.tree)
}

func TestDo_APathThatTheEngineCannotTakeRunsNoGit(t *testing.T) {
	t.Parallel()

	r := newCallRig(t)
	link, file, closed := filepath.Join(r.root, "link"), filepath.Join(r.root, "file"), filepath.Join(r.root, "closed")

	require.NoError(t, os.Symlink(r.tree, link))
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	require.NoError(t, os.Mkdir(closed, 0o700))
	readOnly(t, closed)

	for name, args := range map[string][]string{
		"an add at a link":                    {"worktree", "add", link},
		"an add below a file":                 {"worktree", "add", filepath.Join(file, "trees", "item")},
		"an add in a folder that is closed":   {"worktree", "add", filepath.Join(closed, "item")},
		"a move with no new path":             {"worktree", "move", r.tree},
		"a move of a link":                    {"worktree", "move", link, filepath.Join(r.root, "moved")},
		"a move into a folder that is closed": {"worktree", "move", r.tree, filepath.Join(closed, "item")},
		"a remove of a link":                  {"worktree", "remove", link},
	} {
		out := r.call.do(t.Context(), args)
		require.Error(t, out.SetupErr, name)
		assert.Equal(t, exitRefused, out.ExitCode, name)
		assert.Empty(t, out.Stdout, name)
	}

	assert.FileExists(t, filepath.Join(r.tree, dotGit))
	assert.NoFileExists(t, filepath.Join(r.record, movedRef), "a move that did not happen leaves no note")
}

func TestDo_AMoveThatCannotBeEndedRunsNoGit(t *testing.T) {
	t.Parallel()

	r := newCallRig(t)
	require.NoError(t, os.WriteFile(filepath.Join(r.record, movedRef), []byte("/none/.git\n"), 0o600))
	readOnly(t, r.record)

	for name, args := range map[string][]string{
		"add":   {"worktree", "add", filepath.Join(r.root, "trees", "second")},
		"move":  {"worktree", "move", r.tree, filepath.Join(r.root, "moved")},
		"prune": {"worktree", "prune"},
	} {
		out := r.call.do(t.Context(), args)
		require.ErrorIs(t, out.SetupErr, fs.ErrPermission, name)
		assert.Contains(t, out.Stderr, "end the move of a worktree", name)
		assert.Empty(t, out.Stdout, name)
	}

	assert.NoDirExists(t, filepath.Join(r.root, "trees", "second"))
}

func TestMove_ARecordThatCannotBeWrittenLeavesTheFolder(t *testing.T) {
	t.Parallel()

	r := newCallRig(t)
	readOnly(t, r.record)

	out := r.call.move([]string{r.tree, filepath.Join(r.root, "moved")})
	require.ErrorIs(t, out.SetupErr, fs.ErrPermission)
	assert.DirExists(t, r.tree)
	assert.NoDirExists(t, filepath.Join(r.root, "moved"))
}

func TestWriteNew_AFolderInThePlaceOfTheFileIsAnError(t *testing.T) {
	t.Parallel()

	r := newCallRig(t)

	err := r.call.inClone(func(clone *os.Root) error { return writeNew(clone, dotGit, "text") })
	require.Error(t, err)
	assert.DirExists(t, r.record)
}

func TestInClone_ACloneThatIsMissingIsAnError(t *testing.T) {
	t.Parallel()

	err := call{clone: filepath.Join(t.TempDir(), "none")}.inClone(func(*os.Root) error { return nil })
	assert.ErrorIs(t, err, fs.ErrNotExist)
}

// Under some enforcers git empties the folder and cannot remove it, because the folder that holds it is closed.
func TestRemove_TheEngineRemovesAFolderThatGitEmptied(t *testing.T) {
	t.Parallel()

	r := newCallRig(t)
	empty := filepath.Join(r.root, "trees", "empty")
	require.NoError(t, os.Mkdir(empty, 0o700))

	out := r.call.do(t.Context(), []string{"worktree", "remove", empty})
	assert.Zero(t, out.ExitCode)
	assert.NoDirExists(t, empty)
}

func TestNamedPaths_HoldsThePathOfALinkAndTheOneThatItLeadsTo(t *testing.T) {
	t.Parallel()

	r := newCallRig(t)
	link := filepath.Join(r.root, "link")
	require.NoError(t, os.Symlink(r.tree, link))

	assert.Equal(t, []string{link, r.tree, r.root}, namedPaths([]string{"fetch", "--upload-pack=" + link, r.root, "main"}))
}

func TestCallOf_AWorkFolderThatIsALinkIsRefused(t *testing.T) {
	t.Parallel()

	r := newCallRig(t)
	link := filepath.Join(r.root, "link")
	require.NoError(t, os.Symlink(r.tree, link))

	guard := NewGuard(func(context.Context) (gitreads.Tools, error) { return gitreads.Tools{}, nil }, func(string) bool { return false }, &Folders{})
	run := NewRepositories(r.root, guard).Runner(r.tree, 0)

	_, err := run.callOf(t.Context(), proc.ExecRunner{Dir: r.tree})
	require.NoError(t, err)

	_, err = run.callOf(t.Context(), proc.ExecRunner{Dir: link})
	require.ErrorIs(t, err, sandbox.ErrLinkedPath)
}

func TestReads_APathThatIsMissingOrNotAbsoluteStopsNoCall(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	assert.True(t, call{}.reads(""))
	assert.True(t, call{}.reads(filepath.Join(dir, "none")))
	assert.False(t, call{}.reads(dir))
	assert.True(t, call{write: []string{dir}}.reads(dir))
}

func TestReadConfig_AFolderThatTheEngineDidNotMakeIsRefused(t *testing.T) {
	t.Parallel()

	out := NewRepositories(t.TempDir(), Guard{}).Runner(t.TempDir(), 0).ReadConfig(t.Context(), "user.name")
	assert.ErrorIs(t, out.SetupErr, ErrUnknownRepository)
}

func TestFolderCall_ACopyWritesItsProjectFolderAndTheGitFolderThatTheRunKept(t *testing.T) {
	t.Parallel()

	r := newCallRig(t)
	copied, kept, plain := filepath.Join(r.root, "copy"), filepath.Join(r.root, "kept"), filepath.Join(r.root, "plain")

	for _, dir := range []string{copied, kept, plain} {
		require.NoError(t, os.Mkdir(dir, 0o700))
	}

	guard := NewGuard(func(context.Context) (gitreads.Tools, error) { return gitreads.Tools{}, nil }, func(string) bool { return false }, &Folders{})
	run := NewRepositories(r.root, guard).Folder("p", copied, 0)

	made, err := run.callOf(WithProjectFolder(t.Context(), plain), run.ExecRunner)
	require.NoError(t, err)
	assert.Equal(t, []string{copied, plain}, made.write, "a project folder with no git folder outside it")

	guard.KeepGitFolder(r.tree, kept)

	made, err = run.callOf(WithProjectFolder(t.Context(), r.tree), run.ExecRunner)
	require.NoError(t, err)
	assert.Equal(t, []string{copied, r.tree, kept}, made.write, "the folder that the run kept")
	assert.Equal(t, []string{r.tree}, made.read)

	require.NoError(t, os.Remove(filepath.Join(r.tree, dotGit)))
	require.NoError(t, os.Mkdir(filepath.Join(r.tree, dotGit), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(r.tree, dotGit, headFile), nil, 0o600))

	made, err = run.callOf(WithProjectFolder(t.Context(), r.tree), run.ExecRunner)
	require.NoError(t, err)
	assert.Equal(t, []string{copied, r.tree, kept}, made.write, "a .git folder that appears later changes nothing")

	_, err = run.callOf(WithProjectFolder(t.Context(), filepath.Join(r.root, "none")), run.ExecRunner)
	require.ErrorIs(t, err, fs.ErrNotExist)

	gone := NewRepositories(r.root, guard).Folder("p", filepath.Join(r.root, "none"), 0)
	_, err = gone.callOf(t.Context(), gone.ExecRunner)
	require.ErrorIs(t, err, fs.ErrNotExist)

	require.NoError(t, os.Remove(kept))
	require.NoError(t, os.Symlink(plain, kept))

	_, err = run.callOf(WithProjectFolder(t.Context(), r.tree), run.ExecRunner)
	require.ErrorIs(t, err, sandbox.ErrLinkedPath, "the kept folder became a link")
}

func TestProgramOf_ReturnsTheFileThatTheShellStarts(t *testing.T) {
	t.Parallel()

	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "tool"), nil, 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(bin, "folder"), 0o700))

	env := []string{"HOME=/home/o", "PATH=/none:" + bin}
	for command, want := range map[string]string{
		"tool clean -- %f": filepath.Join(bin, "tool"), "folder": "", "missing x": "", "": "", "~/bin/x %f": "/home/o/bin/x",
		`"/opt/a b/x" y`: "/opt/a b/x", "'/opt/x' y": "/opt/x", " ./x": "./x",
	} {
		assert.Equal(t, want, programOf(command, env), command)
	}

	assert.Empty(t, programOf("tool", nil))
}

func TestAlternatesOf_ReadsEachFolderOfTheList(t *testing.T) {
	t.Parallel()

	common := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(common, "objects", "info"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(common, alternates), []byte("# a note\n\n/other/objects\n../near\n"), 0o600))

	assert.Equal(t, []setting{{alternates, "/other/objects"}, {alternates, filepath.Join(common, "near")}}, alternatesOf(common))
	assert.Empty(t, alternatesOf(t.TempDir()))
}

func TestGitFolder_AGitFileThatNamesAFolderOfAnotherWorkTreeNamesNone(t *testing.T) {
	t.Parallel()

	r := newCallRig(t)
	dot, folder := filepath.Join(r.tree, dotGit), filepath.Join(r.root, "separate")
	require.NoError(t, os.Mkdir(folder, 0o700))

	write := func(path, text string) {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	}

	write(dot, "gitdir: ../../separate\n")
	assert.Empty(t, GitFolder(r.tree), "a folder with no HEAD")

	write(filepath.Join(folder, headFile), "ref: refs/heads/main\n")
	assert.Empty(t, GitFolder(r.tree), "a folder with no config")

	for config, want := range map[string]string{
		"[core]\n\tbare = false\n":                     folder,
		"[core]\n\tbare = true\n":                      "",
		"[core]\n\tworktree = ../trees/item\n":         folder,
		"[core]\n\tworktree = \"" + r.tree + "\"\n":    folder,
		"[core]\n\tworktree = ../trees\n":              "",
		"[core]\n\tworktree = /none\n\tbare = false\n": "",
	} {
		write(filepath.Join(folder, configFile), config)
		assert.Equal(t, want, GitFolder(r.tree), config)
	}

	write(filepath.Join(r.call.clone, dotGit, headFile), "ref: refs/heads/main\n")
	write(filepath.Join(r.call.clone, dotGit, configFile), "[core]\n\tbare = false\n")
	write(dot, "gitdir: "+filepath.Join(r.call.clone, dotGit)+"\n")
	assert.Empty(t, GitFolder(r.tree), "the git folder of another repository")

	write(dot, "no pointer\n")
	assert.Empty(t, GitFolder(r.tree))
}

func TestGitFolder_ARecordWithNoGitdirFileNamesNoFolder(t *testing.T) {
	t.Parallel()

	r := newCallRig(t)
	require.NoError(t, os.WriteFile(filepath.Join(r.call.clone, dotGit, headFile), []byte("ref: refs/heads/main\n"), 0o600))
	require.Equal(t, filepath.Join(r.call.clone, dotGit), GitFolder(r.tree))

	require.NoError(t, os.Remove(filepath.Join(r.record, gitdirRef)))
	assert.Empty(t, GitFolder(r.tree))
}

func TestCallOf_AProjectFolderWithNoEnforcerToRunItIsRefused(t *testing.T) {
	t.Parallel()

	missing := errors.New("no enforcer runs here")
	guard := NewGuard(func(context.Context) (gitreads.Tools, error) { return gitreads.Tools{}, missing }, func(string) bool { return false }, &Folders{})

	_, err := Runner{guard: guard}.folderCall(t.Context(), proc.ExecRunner{Dir: t.TempDir()})
	require.ErrorIs(t, err, missing)
}
