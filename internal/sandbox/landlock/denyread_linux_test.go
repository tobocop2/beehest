package landlock

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// fileMode is the mode of a file that a test makes.
const fileMode = 0o600

// refusalTail is the end of every note that names files.
const refusalTail = " Landlock cannot close a file inside a folder that the step may read, so the step did not start. Move the files out of the work folder or delete them, then run the step again."

// denyPatterns returns the patterns of the .env files of a work folder: the top level and every depth.
func denyPatterns(work string) []string {
	return []string{filepath.Join(work, ".env*"), filepath.Join(work, "**", ".env*")}
}

// recordingHelper returns a program that stands in for the helper and touches the file marker when it runs.
func recordingHelper(t *testing.T) (program, marker string) {
	t.Helper()

	dir := t.TempDir()
	program, marker = filepath.Join(dir, "helper"), filepath.Join(dir, "ran")
	require.NoError(t, exectest.Write(program, "#!/bin/sh\n: > "+marker+"\n"))

	return program, marker
}

// touch makes the files, with their folders, under work.
func touch(t *testing.T, work string, names ...string) {
	t.Helper()

	for _, name := range names {
		path := filepath.Join(work, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), scriptMode))
		require.NoError(t, os.WriteFile(path, nil, fileMode))
	}
}

func TestLandlock_AStartIsRefusedBeforeTheHelperRunsWhenAFileMatchesAPattern(t *testing.T) {
	t.Parallel()

	program, marker := recordingHelper(t)
	e := asHelper(New(), program)
	work := t.TempDir()
	plan := sandbox.Plan{DenyRead: denyPatterns(work)}
	command := sandbox.Command{Argv: []string{"true"}, Dir: work}

	child, err := e.Start(t.Context(), plan, 0, command)
	require.NoError(t, err, "a folder with no matching file starts")
	require.NoError(t, child.Wait())
	require.FileExists(t, marker, "the stand-in helper runs when the start is not refused")
	require.NoError(t, os.Remove(marker))

	touch(t, work, "app/.env")

	child, err = e.Start(t.Context(), plan, 0, command)
	require.ErrorContains(t, err, "app/.env")
	assert.Nil(t, child)
	assert.NoFileExists(t, marker, "the helper never ran")

	code, err := e.Run(t.Context(), plan, 0, command)
	require.ErrorContains(t, err, "app/.env", "Run refuses as Start does")
	assert.Zero(t, code)
	assert.NoFileExists(t, marker)
}

func TestLandlock_TheNoteNamesTheFilesRelativeToTheWorkFolder(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		files []string
		want  string
	}{
		{"one file", []string{"app/.env", "app/main.go"}, "The work folder holds one file whose name starts with .env: app/.env." + refusalTail},
		{"two files", []string{"app/.env", ".env.example"}, "The work folder holds 2 files whose names start with .env: .env.example, app/.env." + refusalTail},
		{"five files", []string{".env", ".env.a", ".env.b", ".env.c", ".env.d"}, "The work folder holds 5 files whose names start with .env: .env, .env.a, .env.b, .env.c, .env.d." + refusalTail},
		{"seven files", []string{".env", ".env.a", ".env.b", ".env.c", ".env.d", ".env.e", ".env.f"}, "The work folder holds 7 files whose names start with .env: .env, .env.a, .env.b, .env.c, .env.d and 2 more." + refusalTail},
		{"a folder is not a file", []string{".envs/readme", "x/.envdir/inner", ".env.x"}, "The work folder holds one file whose name starts with .env: .env.x." + refusalTail},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			work := t.TempDir()
			touch(t, work, c.files...)

			_, err := New().Start(t.Context(), sandbox.Plan{DenyRead: denyPatterns(work)}, 0, sandbox.Command{Argv: []string{"true"}, Dir: work})
			require.EqualError(t, err, c.want)
		})
	}
}

func TestLandlock_AFileThatTheStepMakesAfterTheStartIsNotRefused(t *testing.T) {
	t.Parallel()

	work := t.TempDir()
	program := filepath.Join(t.TempDir(), "helper")
	require.NoError(t, exectest.Write(program, "#!/bin/sh\n: > "+filepath.Join(work, ".env")+"\n"))

	e := asHelper(New(), program)
	plan := sandbox.Plan{DenyRead: denyPatterns(work)}
	command := sandbox.Command{Argv: []string{"true"}, Dir: work}

	child, err := e.Start(t.Context(), plan, 0, command)
	require.NoError(t, err)
	require.NoError(t, child.Wait())
	require.FileExists(t, filepath.Join(work, ".env"), "the step made the file")

	_, err = e.Start(t.Context(), plan, 0, command)
	require.ErrorContains(t, err, "The work folder holds one file", "the next start finds the file")
}

func TestLandlock_AFolderThatCannotBeListedRefusesTheStart(t *testing.T) {
	t.Parallel()

	e := New()
	e.walk = func(root string, fn fs.WalkDirFunc) error {
		return fn(root+"/locked", nil, errors.New("permission denied"))
	}

	_, err := e.Start(t.Context(), sandbox.Plan{DenyRead: []string{"/w/.env*"}}, 0, sandbox.Command{Argv: []string{"true"}})
	require.EqualError(t, err, "The step did not start. Beehest cannot list /w/locked to look for files whose names start with .env, because permission denied. Make the folder readable or remove it, then run the step again.")

	missing := filepath.Join(t.TempDir(), "gone")
	_, err = New().Start(t.Context(), sandbox.Plan{DenyRead: denyPatterns(missing)}, 0, sandbox.Command{Argv: []string{"true"}})
	require.ErrorContains(t, err, "Beehest cannot list "+missing+" to look for files", "the real walk of a folder that is not there refuses the start")
}

func TestLandlock_AStartWithNoPatternWalksNothing(t *testing.T) {
	t.Parallel()

	program, marker := recordingHelper(t)
	e := asHelper(New(), program)
	e.walk = func(string, fs.WalkDirFunc) error { return errors.New("the walk ran") }

	for _, patterns := range [][]string{nil, {}} {
		child, err := e.Start(t.Context(), sandbox.Plan{DenyRead: patterns}, 0, sandbox.Command{Argv: []string{"true"}, Dir: t.TempDir()})
		require.NoError(t, err)
		require.NoError(t, child.Wait())
		require.FileExists(t, marker)
		require.NoError(t, os.Remove(marker))
	}
}

func TestLandlock_APatternThatIsNotValidRefusesTheStart(t *testing.T) {
	t.Parallel()

	_, err := New().Start(t.Context(), sandbox.Plan{DenyRead: []string{"/w/[.env"}}, 0, sandbox.Command{Argv: []string{"true"}})

	require.EqualError(t, err, "The step did not start. The deny pattern /w/[.env is not a valid pattern, so Beehest cannot look for the files that it names. Correct the pattern, then run the step again.")
}

func TestLandlock_ThePatternsOfTwoFoldersWalkEachFolderOnce(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"/w"}, patternRoots([]string{"/w/.env*", "/w/**/.env*", "/w/exact.txt"}))
	assert.Equal(t, []string{"/a", "/b/c"}, patternRoots([]string{"/a/.env*", "/b/c/*/x", "/a/**/y"}))
	assert.Equal(t, []string{"/"}, patternRoots([]string{"/*"}))
	assert.Equal(t, []string{"/a/b"}, patternRoots([]string{"/a/b/*/c"}))
	assert.Empty(t, patternRoots(nil))
}

func TestLandlock_TheNoteCountsTheFilesBeyondTheFifth(t *testing.T) {
	t.Parallel()

	names := make([]string, 0, 12)
	for i := range 12 {
		names = append(names, ".env."+strconv.Itoa(i))
	}

	assert.Contains(t, string(foundNote(names)), ".env.0, .env.1, .env.2, .env.3, .env.4 and 7 more.")
}
