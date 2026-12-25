package sandbox

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// linked makes a folder and a link to it in a new folder, and returns the real path of the new folder.
func linked(t *testing.T) string {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "real"), 0o700))
	require.NoError(t, os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "link")))

	return dir
}

func TestExactPath_FollowsTheFolderAndRefusesALinkAtTheLastName(t *testing.T) {
	t.Parallel()

	dir := linked(t)

	got, err := ExactPath(filepath.Join(dir, "link", "new"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "real", "new"), got)

	_, err = ExactPath(filepath.Join(dir, "link"))
	require.ErrorIs(t, err, ErrLinkedPath)
	require.ErrorContains(t, err, filepath.Join(dir, "link"))

	_, err = ExactPath(filepath.Join(dir, "gone", "new"))
	require.ErrorIs(t, err, os.ErrNotExist)

	_, err = ExactPath(filepath.Join(dir, "real", string(make([]byte, 300))))
	assert.Error(t, err, "a name that cannot be read is an error")
}

func TestRealPath_FollowsAPathOfTheOwnerAndKeepsOneThatDoesNotExist(t *testing.T) {
	t.Parallel()

	dir := linked(t)

	assert.Equal(t, filepath.Join(dir, "real"), RealPath(filepath.Join(dir, "link")))
	assert.Equal(t, "/no/such/path", RealPath("/no/such/path"))
}

func TestExecuteAndLaunch_AWritePathThatIsALinkStartsNoCommand(t *testing.T) {
	t.Parallel()

	dir := linked(t)
	e := &recording{}
	plan := Plan{Write: []string{filepath.Join(dir, "real"), filepath.Join(dir, "link")}}

	_, err := Execute(t.Context(), e, plan, Command{Argv: []string{"true"}})
	require.ErrorIs(t, err, ErrLinkedPath)

	_, _, err = Launch(t.Context(), e, plan, Command{Argv: []string{"true"}})
	require.ErrorIs(t, err, ErrLinkedPath)
	assert.Empty(t, e.cmd.Argv, "the enforcer got no command")

	plan.Write = []string{filepath.Join(dir, "link", "new"), "/no/such/folder/file"}
	_, err = Execute(t.Context(), e, plan, Command{Argv: []string{"true"}})
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(dir, "real", "new"), "/no/such/folder/file"}, e.plan.Write)
}

func TestExecute_AClosedPathThatIsALinkStartsNoCommand(t *testing.T) {
	t.Parallel()

	dir := linked(t)
	e := &recording{}

	_, err := Execute(t.Context(), e, Plan{Write: []string{dir}, DenyWrite: []string{filepath.Join(dir, "link")}}, Command{Argv: []string{"true"}})
	require.ErrorIs(t, err, ErrLinkedPath)
	assert.Empty(t, e.cmd.Argv, "the enforcer got no command")
}

func TestPlan_ClosedWritesNamesThePathsThatExistInAWriteFolder(t *testing.T) {
	t.Parallel()

	dir := linked(t)
	real := filepath.Join(dir, "real")
	require.NoError(t, os.Mkdir(filepath.Join(real, ".git"), 0o700))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "realm"), 0o700))

	plan := Plan{Write: []string{real}, DenyWrite: []string{real, filepath.Join(real, ".git"), filepath.Join(real, "gone"), filepath.Join(dir, "realm")}}

	assert.Equal(t, []string{real, filepath.Join(real, ".git")}, plan.ClosedWrites())
	assert.Empty(t, Plan{DenyWrite: []string{real}}.ClosedWrites())
}

func TestOpenExact_OpensAPathAndFollowsNoLink(t *testing.T) {
	t.Parallel()

	dir := linked(t)
	folder := filepath.Join(dir, "real")
	require.NoError(t, os.WriteFile(filepath.Join(folder, "file"), []byte("text"), 0o600))

	for _, path := range []string{"/", folder, filepath.Join(folder, "file"), folder + "/../real/"} {
		opened, err := OpenExact(path)
		require.NoError(t, err, path)

		found, err := opened.Stat()
		require.NoError(t, err, path)

		want, err := os.Stat(path)
		require.NoError(t, err, path)
		assert.True(t, os.SameFile(want, found), path)
		require.NoError(t, opened.Close())
	}

	for _, path := range []string{filepath.Join(dir, "link"), filepath.Join(dir, "link", "file")} {
		_, err := OpenExact(path)
		require.Error(t, err, path)
		require.NotErrorIs(t, err, fs.ErrNotExist, path)
	}

	_, err := OpenExact(filepath.Join(dir, "link"))
	require.ErrorIs(t, err, ErrLinkedPath)

	for _, path := range []string{"", "real", filepath.Join(folder, "none"), filepath.Join(folder, "none", "below")} {
		_, err := OpenExact(path)
		assert.ErrorIs(t, err, fs.ErrNotExist, path)
	}
}

func TestExecute_AWritePathThroughALinkCanStillBeReadByItsFirstName(t *testing.T) {
	t.Parallel()

	dir := linked(t)
	e := &recording{}
	first := filepath.Join(dir, "link", "new")

	_, err := Execute(t.Context(), e, Plan{Read: []string{"/usr"}, Write: []string{dir, first}}, Command{Argv: []string{"true"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"/usr", first}, e.plan.Read)
}

func TestPlan_FixedFoldersNamesTheWriteFoldersAndEachFolderAboveAClosedPath(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	work, nested, file := filepath.Join(dir, "work"), filepath.Join(dir, "work", "a"), filepath.Join(dir, "file")
	require.NoError(t, os.MkdirAll(nested, 0o700))
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	plan := Plan{
		Write:     []string{work + "/", nested, file, filepath.Join(dir, "none")},
		DenyWrite: []string{filepath.Join(nested, "b", "closed"), filepath.Join(dir, "beside", "closed")},
	}
	assert.Equal(t, []string{nested, filepath.Join(nested, "b")}, plan.Holders(), "the outermost write folder is not one")
	assert.Equal(t, []string{work, nested, filepath.Join(nested, "b")}, plan.FixedFolders())
	assert.Equal(t, []string{"/"}, Plan{Write: []string{"/"}, DenyWrite: []string{"/closed"}}.FixedFolders())
}
