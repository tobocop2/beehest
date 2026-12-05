package landlock

import (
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

// denyPatterns returns the patterns of the .env files of a work folder: the top level and every depth. The folder is quoted, as a caller must.
func denyPatterns(work string) []string {
	quoted := sandbox.QuoteGlob(work)

	return []string{quoted + "/.env*", quoted + "/**/.env*"}
}

// named is the entry of the note for the file name under work, which the top level pattern or the pattern of every depth names.
func named(work, name string, deep bool) string {
	pattern := denyPatterns(work)[0]
	if deep {
		pattern = denyPatterns(work)[1]
	}

	return work + "/" + name + " (pattern " + pattern + ")"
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

func TestLandlock_TheNoteNamesTheFilesAndThePatternThatMatchedEach(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		files []string
		want  func(work string) string
	}{
		{"one file", []string{"app/.env", "app/main.go"}, func(w string) string {
			return "The work folder holds one file that a deny pattern names: " + named(w, "app/.env", true) + "." + refusalTail
		}},
		{"two files", []string{"app/.env", ".env.example"}, func(w string) string {
			return "The work folder holds 2 files that a deny pattern names: " + named(w, ".env.example", false) + ", " + named(w, "app/.env", true) + "." + refusalTail
		}},
		{"seven files", []string{".env", ".env.a", ".env.b", ".env.c", ".env.d", ".env.e", ".env.f"}, func(w string) string {
			return "The work folder holds 7 files that a deny pattern names: " + named(w, ".env", false) + ", " + named(w, ".env.a", false) + ", " +
				named(w, ".env.b", false) + ", " + named(w, ".env.c", false) + ", " + named(w, ".env.d", false) + " and 2 more." + refusalTail
		}},
		{"a folder is not a file", []string{".envs/readme", "x/.envdir/inner", ".env.x"}, func(w string) string {
			return "The work folder holds one file that a deny pattern names: " + named(w, ".env.x", false) + "." + refusalTail
		}},
		{"a name in upper case or in mixed case", []string{".ENV", "a/b/.Env.Local"}, func(w string) string {
			return "The work folder holds 2 files that a deny pattern names: " + named(w, ".ENV", false) + ", " + named(w, "a/b/.Env.Local", true) + "." + refusalTail
		}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			work := t.TempDir()
			touch(t, work, c.files...)

			_, err := New().Start(t.Context(), sandbox.Plan{DenyRead: denyPatterns(work)}, 0, sandbox.Command{Argv: []string{"true"}, Dir: work})
			require.EqualError(t, err, c.want(work))
		})
	}
}

func TestLandlock_TheNoteNamesThePatternOfAFileThatIsNotAnEnvFile(t *testing.T) {
	t.Parallel()

	work := t.TempDir()
	touch(t, work, "secrets/key.pem")
	pattern := sandbox.QuoteGlob(work) + "/secrets/key.pem"

	_, err := New().Start(t.Context(), sandbox.Plan{DenyRead: []string{pattern}}, 0, sandbox.Command{Argv: []string{"true"}, Dir: work})

	require.EqualError(t, err, "The work folder holds one file that a deny pattern names: "+work+"/secrets/key.pem (pattern "+pattern+")."+refusalTail)
}

func TestLandlock_AWorkFolderWithAGlobCharacterInItsNameIsSearched(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"proj[1]", "proj{a,b}", "proj?x", "proj*x", `proj\x`, "proj]x}"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			work := filepath.Join(t.TempDir(), name)
			touch(t, work, ".env", "a/.env.local")

			_, err := New().Start(t.Context(), sandbox.Plan{DenyRead: denyPatterns(work)}, 0, sandbox.Command{Argv: []string{"true"}, Dir: work})

			require.ErrorContains(t, err, "The work folder holds 2 files that a deny pattern names: "+work+"/.env")
		})
	}
}

func TestLandlock_AWorkFolderThatIsALinkIsSearched(t *testing.T) {
	t.Parallel()

	target := t.TempDir()
	touch(t, target, "a/.env")

	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(target, link))

	_, err := New().Start(t.Context(), sandbox.Plan{DenyRead: denyPatterns(link)}, 0, sandbox.Command{Argv: []string{"true"}, Dir: link})

	require.ErrorContains(t, err, "The work folder holds one file that a deny pattern names: "+link+"/a/.env")
}

func TestLandlock_ALinkBelowTheWorkFolderIsNotFollowedAndALinkNamedLikeAFileIsOne(t *testing.T) {
	t.Parallel()

	outside := t.TempDir()
	touch(t, outside, ".env")

	work := t.TempDir()
	require.NoError(t, os.Symlink(outside, filepath.Join(work, "out")))

	program, marker := recordingHelper(t)
	child, err := asHelper(New(), program).Start(t.Context(), sandbox.Plan{DenyRead: denyPatterns(work)}, 0, sandbox.Command{Argv: []string{"true"}, Dir: work})
	require.NoError(t, err, "the file outside the work folder is outside the grant, and the link is not followed")
	require.NoError(t, child.Wait())
	require.FileExists(t, marker)

	require.NoError(t, os.Symlink(filepath.Join(work, "gone"), filepath.Join(work, ".env")))

	_, err = New().Start(t.Context(), sandbox.Plan{DenyRead: denyPatterns(work)}, 0, sandbox.Command{Argv: []string{"true"}, Dir: work})
	require.ErrorContains(t, err, "The work folder holds one file that a deny pattern names: "+work+"/.env", "a link named .env is a file that is closed")
}

func TestLandlock_APatternWithNoGlobNamesOneFileAndAFolderOrAMissingPathIsNotAFile(t *testing.T) {
	t.Parallel()

	work := t.TempDir()
	touch(t, work, "secrets/key.pem", "back/a\\b")
	require.NoError(t, os.Mkdir(filepath.Join(work, "folder"), scriptMode))

	program, marker := recordingHelper(t)
	e := asHelper(New(), program)
	quoted := sandbox.QuoteGlob(work)

	for _, pattern := range []string{quoted + "/folder", quoted + "/missing", quoted + "/missing/inner", sandbox.QuoteGlob(filepath.Join(work, "gone")) + "/**/.env*"} {
		child, err := e.Start(t.Context(), sandbox.Plan{DenyRead: []string{pattern}}, 0, sandbox.Command{Argv: []string{"true"}, Dir: work})
		require.NoError(t, err, pattern)
		require.NoError(t, child.Wait())
		require.NoError(t, os.Remove(marker))
	}

	_, err := e.Start(t.Context(), sandbox.Plan{DenyRead: []string{quoted + `/back/a\\b`}}, 0, sandbox.Command{Argv: []string{"true"}, Dir: work})
	require.ErrorContains(t, err, "The work folder holds one file that a deny pattern names: "+work+`/back/a\b`, "a file with a backslash in its name is found by its literal pattern")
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

	if os.Geteuid() == 0 {
		t.Skip("root lists every folder")
	}

	work := t.TempDir()
	locked := filepath.Join(work, "locked")
	require.NoError(t, os.Mkdir(locked, scriptMode))
	require.NoError(t, exectest.ChmodFolder(locked, 0))
	t.Cleanup(func() { assert.NoError(t, exectest.ChmodFolder(locked, scriptMode)) })

	_, err := New().Start(t.Context(), sandbox.Plan{DenyRead: denyPatterns(work)}, 0, sandbox.Command{Argv: []string{"true"}, Dir: work})

	require.ErrorContains(t, err, "The step did not start. Beehest cannot look for the files of the deny pattern "+denyPatterns(work)[1]+", because ")
	require.ErrorContains(t, err, "permission denied")

	_, err = New().Start(t.Context(), sandbox.Plan{DenyRead: []string{sandbox.QuoteGlob(work) + "/locked/secret"}}, 0, sandbox.Command{Argv: []string{"true"}, Dir: work})
	require.ErrorContains(t, err, "permission denied", "a file below a folder that cannot be read is not reported as missing")
}

func TestLandlock_AStartWithNoPatternStartsTheHelper(t *testing.T) {
	t.Parallel()

	program, marker := recordingHelper(t)
	e := asHelper(New(), program)

	for _, patterns := range [][]string{nil, {}} {
		child, err := e.Start(t.Context(), sandbox.Plan{DenyRead: patterns}, 0, sandbox.Command{Argv: []string{"true"}, Dir: t.TempDir()})
		require.NoError(t, err)
		require.NoError(t, child.Wait())
		require.FileExists(t, marker)
		require.NoError(t, os.Remove(marker))
	}
}

func TestLandlock_APatternThatTheEnforcersWouldReadInDifferentWaysRefusesTheStart(t *testing.T) {
	t.Parallel()

	for i, pattern := range []string{"/w/[.env", "/w/?nv", "/w/{a,b}", "relative/.env", "/w/a**b", "/w/**"} {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()

			_, err := New().Start(t.Context(), sandbox.Plan{DenyRead: []string{pattern}}, 0, sandbox.Command{Argv: []string{"true"}})

			require.EqualError(t, err, "The step did not start. "+sandbox.ErrDenyPattern.Error()+": "+pattern+". Correct the pattern, then run the step again.")
		})
	}
}

func TestLandlock_APatternAtTheRootOfTheFileSystemIsSearchedFromTheRoot(t *testing.T) {
	t.Parallel()

	got, err := matching("/bin*")

	require.NoError(t, err)
	assert.Contains(t, got, "/bin")
}

func TestLandlock_TheNoteListsTheFilesInTheOrderOfTheirPaths(t *testing.T) {
	t.Parallel()

	got := listOf([]hit{{"/w/.env", "p0"}, {"/w/.a/.env", "p1"}})

	assert.Equal(t, "/w/.a/.env (pattern p1), /w/.env (pattern p0)", got)
}

func TestLandlock_TheWalkReturnsPathsInTheOrderOfTheirNames(t *testing.T) {
	t.Parallel()

	work := t.TempDir()
	touch(t, work, "x/.env", "x.y/.env")

	got, err := walk(work, "**/.env")

	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(work, "x.y/.env"), filepath.Join(work, "x/.env")}, got)
}
