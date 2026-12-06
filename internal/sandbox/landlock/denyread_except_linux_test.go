package landlock

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// exceptPlan returns the plan of a work folder with the deny patterns of the .env files and the open names of the product.
func exceptPlan(work string) sandbox.Plan {
	return sandbox.Plan{DenyRead: denyPatterns(work), DenyReadExcept: model.EnvOpenNames()}
}

// startsWith asserts that the step starts under the plan: the stand-in helper runs.
func startsWith(t *testing.T, plan sandbox.Plan, work string) {
	t.Helper()

	program, marker := recordingHelper(t)

	child, err := asHelper(New(), program).Start(t.Context(), plan, 0, sandbox.Command{Argv: []string{"true"}, Dir: work})
	require.NoError(t, err)
	require.NoError(t, child.Wait())
	require.FileExists(t, marker, "the stand-in helper runs when the start is not refused")
}

func TestLandlock_AnExampleFileOfTheExceptionListDoesNotRefuseTheStart(t *testing.T) {
	t.Parallel()

	work := t.TempDir()
	touch(t, work, ".env.example", ".env.sample", ".env.template", ".env.dist")

	_, err := New().Start(t.Context(), sandbox.Plan{DenyRead: denyPatterns(work)}, 0, sandbox.Command{Argv: []string{"true"}, Dir: work})
	require.ErrorContains(t, err, "The work folder holds 4 files", "with no exception list the four files refuse the start")

	startsWith(t, exceptPlan(work), work)
}

func TestLandlock_AnExampleFileInADependencyFolderDoesNotRefuseTheStart(t *testing.T) {
	t.Parallel()

	work := t.TempDir()
	touch(t, work, "node_modules/pkg/.env.example", "a/b/c/.env.sample")

	_, err := New().Start(t.Context(), sandbox.Plan{DenyRead: denyPatterns(work)}, 0, sandbox.Command{Argv: []string{"true"}, Dir: work})
	require.ErrorContains(t, err, "The work folder holds 2 files", "with no exception list the files at depth refuse the start")

	startsWith(t, exceptPlan(work), work)
}

func TestLandlock_AnExceptionNameMatchesInAnyCase(t *testing.T) {
	t.Parallel()

	work := t.TempDir()
	touch(t, work, ".ENV.EXAMPLE", "x/.Env.Dist")

	startsWith(t, exceptPlan(work), work)

	_, err := New().Start(t.Context(), sandbox.Plan{DenyRead: denyPatterns(work), DenyReadExcept: []string{".ENV.example"}}, 0, sandbox.Command{Argv: []string{"true"}, Dir: work})
	require.EqualError(t, err, "The work folder holds one file that a deny pattern names: "+named(work, "x/.Env.Dist", true)+"."+refusalTail, "the list is read in any case too")
}

func TestLandlock_ANameThatOnlyStartsWithAnExceptionNameStillRefuses(t *testing.T) {
	t.Parallel()

	for _, name := range []string{".env", ".env.example.local", ".env.examples", ".env.exampl", ".env.example~", ".env.local", ".env.production"} {
		work := t.TempDir()
		touch(t, work, name, ".env.example")

		_, err := New().Start(t.Context(), exceptPlan(work), 0, sandbox.Command{Argv: []string{"true"}, Dir: work})

		require.EqualError(t, err, "The work folder holds one file that a deny pattern names: "+named(work, name, false)+"."+refusalTail, name)
	}
}

func TestLandlock_ALinkNamedLikeAnExceptionStillRefuses(t *testing.T) {
	t.Parallel()

	secret := t.TempDir()
	touch(t, secret, ".env")

	work := t.TempDir()
	touch(t, work, ".env.sample")
	require.NoError(t, os.Symlink(filepath.Join(secret, ".env"), filepath.Join(work, ".env.example")))
	require.NoError(t, os.Symlink(filepath.Join(work, "gone"), filepath.Join(work, ".env.dist")))
	require.NoError(t, os.MkdirAll(filepath.Join(work, "a"), scriptMode))
	require.NoError(t, syscall.Mkfifo(filepath.Join(work, "a", ".env.template"), fileMode))

	_, err := New().Start(t.Context(), exceptPlan(work), 0, sandbox.Command{Argv: []string{"true"}, Dir: work})

	require.EqualError(t, err, "The work folder holds 3 files that a deny pattern names: "+named(work, ".env.dist", false)+", "+named(work, ".env.example", false)+", "+
		named(work, "a/.env.template", true)+"."+refusalTail, "a link to a secret, a link to nothing and a pipe stay closed, and the regular file with an open name does not count")
}

func TestLandlock_AnExampleFileNextToASecretLeavesOnlyTheSecretInTheNote(t *testing.T) {
	t.Parallel()

	work := t.TempDir()
	touch(t, work, ".env", ".env.example", "app/.env.sample", "app/.env.local")

	_, err := New().Start(t.Context(), exceptPlan(work), 0, sandbox.Command{Argv: []string{"true"}, Dir: work})

	require.EqualError(t, err, "The work folder holds 2 files that a deny pattern names: "+named(work, ".env", false)+", "+named(work, "app/.env.local", true)+"."+refusalTail)
}

func TestLandlock_TheExceptionListDoesNotHideAFileOfAPatternThatIsNotAnEnvPattern(t *testing.T) {
	t.Parallel()

	work := t.TempDir()
	touch(t, work, "secrets/key.pem")
	plan := sandbox.Plan{DenyRead: []string{sandbox.QuoteGlob(work) + "/secrets/key.pem"}, DenyReadExcept: model.EnvOpenNames()}

	_, err := New().Start(t.Context(), plan, 0, sandbox.Command{Argv: []string{"true"}, Dir: work})

	assert.ErrorContains(t, err, work+"/secrets/key.pem", "a file whose name is not on the list stays a hit")
}

func TestLandlock_AHardLinkNamedLikeAnExceptionStillRefuses(t *testing.T) {
	t.Parallel()

	secret := t.TempDir()
	touch(t, secret, ".env")

	work := t.TempDir()
	touch(t, work, ".env.sample", ".env.dist")
	require.NoError(t, os.Link(filepath.Join(secret, ".env"), filepath.Join(work, ".env.example")))
	require.NoError(t, os.Link(filepath.Join(work, ".env.dist"), filepath.Join(work, ".env.template")))

	_, err := New().Start(t.Context(), exceptPlan(work), 0, sandbox.Command{Argv: []string{"true"}, Dir: work})

	require.EqualError(t, err, "The work folder holds 3 files that a deny pattern names: "+named(work, ".env.dist", false)+", "+named(work, ".env.example", false)+", "+
		named(work, ".env.template", false)+"."+refusalTail, "a second hard link to a secret, and both names of a file with two links, stay closed; the file with one link does not count")
}

func TestLandlock_ANameWithALetterThatOnlyFoldsInUnicodeStillRefuses(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, except string }{
		{".env.\xC5\xBFample", ".env.sample"},
		{".env.\xE2\x84\xAA", ".env.k"},
	} {
		work := t.TempDir()
		touch(t, work, tc.name)
		plan := sandbox.Plan{DenyRead: denyPatterns(work), DenyReadExcept: []string{tc.except}}

		_, err := New().Start(t.Context(), plan, 0, sandbox.Command{Argv: []string{"true"}, Dir: work})

		require.EqualError(t, err, "The work folder holds one file that a deny pattern names: "+named(work, tc.name, false)+"."+refusalTail, tc.name)
	}

	work := t.TempDir()
	touch(t, work, ".env.K")

	startsWith(t, sandbox.Plan{DenyRead: denyPatterns(work), DenyReadExcept: []string{".env.k"}}, work)
}
