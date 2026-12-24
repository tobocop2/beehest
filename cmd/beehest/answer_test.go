package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

func TestAgentRun_TheLastLineOfTheAnswerBecomesTheOutputFileAndTheTextStaysWhole(t *testing.T) {
	t.Parallel()

	const verdict = `{"verdict":"changes"}`

	cases := map[string]struct {
		output, file, text string
		failed             error
	}{
		"an object":             {"session=s1\ntext=" + verdict + "\n", verdict + "\n", verdict, nil},
		"no object":             {"session=s1\ntext=it is good\n", "", "it is good", nil},
		"a run with no session": {"text=" + verdict + "\n", "", verdict, errNoSession},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(t.TempDir(), "output.json")
			require.NoError(t, os.WriteFile(file, nil, 0o600))

			f := newAgentFixture(tc.output, agent.Result{Outcome: agent.OutcomeExited, AnswerFile: file})
			got, err := f.agents.Run(t.Context(), request())

			require.ErrorIs(t, err, tc.failed)
			assert.Equal(t, tc.text, got.Text, "the text of the step keeps every line")

			raw, err := os.ReadFile(file) //nolint:gosec // the file lies in the temp folder of the test
			require.NoError(t, err)
			assert.Equal(t, tc.file, string(raw))
		})
	}
}

// The folder of the output file is open to the run, so the run can leave a link in the place of the file.
func TestAgentRun_TheAnswerReplacesALinkAndNeverGoesThroughIt(t *testing.T) {
	t.Parallel()

	target, file := filepath.Join(t.TempDir(), "owned.txt"), filepath.Join(t.TempDir(), "output.json")
	require.NoError(t, os.WriteFile(target, []byte("keep"), 0o600))
	require.NoError(t, os.Symlink(target, file))

	f := newAgentFixture("session=s1\ntext={}\n", agent.Result{Outcome: agent.OutcomeExited, AnswerFile: file})
	_, err := f.agents.Run(t.Context(), request())
	require.NoError(t, err)

	info, err := os.Lstat(file)
	require.NoError(t, err)
	assert.True(t, info.Mode().IsRegular(), "the link is gone")

	kept, err := os.ReadFile(target) //nolint:gosec // the file lies in the temp folder of the test
	require.NoError(t, err)
	assert.Equal(t, "keep", string(kept))
}

func TestAgentRun_AnOutputFileThatCannotBeWrittenFailsTheStep(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "missing", "output.json")
	f := newAgentFixture("session=s1\ntext={}\n", agent.Result{Outcome: agent.OutcomeExited, AnswerFile: file})

	_, err := f.agents.Run(t.Context(), request())

	require.ErrorContains(t, err, "write the output file "+file)
}
