package workflow_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheck_TheSandboxOfACommandAndOfAWriteTakesACredential(t *testing.T) {
	t.Parallel()

	for _, body := range []string{
		`command(run = ["a"], sandbox = sandbox(credential = "notes", network = ["api.example.org"]))`,
		`write(run = ["a"], sandbox = sandbox(credential = "notes"))`,
		`write(run = ["a"], sandbox = None, stdin = "x")`,
		`command(run = ["a"], sandbox = sandbox(credential = None))`,
	} {
		assert.Empty(t, problemsOf(t, body), body)
	}
}

func TestCheck_RefusesACredentialThatNoStepMayGetAndNamesIt(t *testing.T) {
	t.Parallel()

	for value, want := range map[string]string{
		`"writer"`:  `the credential "writer" belongs to the engine`,
		`"tracker"`: `the credential "tracker" belongs to the engine`,
		`""`:        `"" is not the name of a credential`,
		`"a/b"`:     `"a/b" is not the name of a credential`,
	} {
		got := problemsOf(t, `command(run = ["a"], sandbox = sandbox(credential = `+value+`))`)

		require.Len(t, got, 1, value)
		assert.Contains(t, got[0], want, value)
	}
}

func TestCheck_RefusesTheSandboxOfAWriteThatTheSandboxCannotApply(t *testing.T) {
	t.Parallel()

	got := problemsOf(t, `write(run = ["a"], sandbox = sandbox(), stdin = "x")`)

	require.Len(t, got, 1)
	assert.Contains(t, got[0], "write: sandbox cannot be used together with stdin")
	assert.Contains(t, problemsOf(t, `write(run = ["a"], sandbox = True)`)[0], "sandbox must be sandbox(...) or None, not True")
}
