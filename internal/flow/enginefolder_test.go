package flow

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// engineFiles are the names of the files that the engine writes for a commit.
var engineFiles = []string{commitMessageFile, commitPathsFile, commitObjectFile}

func TestEngineFolder_TheFilesOfTheEngineAreInNoFolderThatTheStepGets(t *testing.T) {
	t.Parallel()

	rig := commitRig(t)

	var request AgentRequest

	rig.h.agents.result = func(got AgentRequest) agent.Result {
		request = got

		commitAsClone(t, rig.dir, "-m", "one", "-m", trailer)
		rig.put(filepath.Join(rig.dir, "a.txt"), "one")
		rig.put(outputPath(got.Prompt), goodOutput)

		return exited
	}

	_, err := rig.run(t, commitFlow(`data = {"k": "v"}, `), "Write to {{ .output_file }}\nRead {{ .data_file }}\n")
	require.NoError(t, err)

	for _, name := range engineFiles {
		found, err := filepath.Glob(filepath.Join(rig.h.opts.StateDir, "*", "*", name))
		require.NoError(t, err)
		require.Len(t, found, 1, name)
		assert.NotEqual(t, filepath.Dir(request.OutputFile), filepath.Dir(found[0]), "the step can write the folder of its output file")

		info, err := os.Stat(filepath.Dir(found[0]))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	}

	entries, err := os.ReadDir(filepath.Dir(request.OutputFile))
	require.NoError(t, err)
	require.Len(t, entries, 1, "the folder holds the output file alone")
}

func TestEngineFolder_AnEntryBesideTheOutputFileChangesNoCommit(t *testing.T) {
	t.Parallel()

	rig := commitRig(t)
	kept := filepath.Join(t.TempDir(), "kept")
	rig.put(kept, "kept")

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		for _, name := range engineFiles {
			require.NoError(t, os.Symlink(kept, filepath.Join(filepath.Dir(request.OutputFile), name)))
		}

		commitAsClone(t, rig.dir, "-m", "one", "-m", trailer)
		rig.put(filepath.Join(rig.dir, "a.txt"), "one")
		rig.put(outputPath(request.Prompt), goodOutput)

		return exited
	}

	_, err := rig.run(t, commitFlow(""), "Write to {{ .output_file }}\n")

	require.NoError(t, err)
	assert.Equal(t, "one\nfix(a): add a file", commitsSince(t, rig.dir, rig.head, "%s"))

	text, err := os.ReadFile(kept) //nolint:gosec // a file of the test
	require.NoError(t, err)
	assert.Equal(t, "kept", string(text))
}

func TestOutputFile_AnotherKindOfFileIsAProblemOfTheOutput(t *testing.T) {
	t.Parallel()

	for name, replace := range map[string]func(t *testing.T, file string) error{
		"a link to a good answer": func(t *testing.T, file string) error {
			t.Helper()

			other := filepath.Join(t.TempDir(), "other.json")
			require.NoError(t, os.WriteFile(other, []byte(`{"verdict":"approve","commit_subject":"fix: other"}`), 0o600))

			return os.Symlink(other, file)
		},
		"a named pipe": func(_ *testing.T, file string) error { return syscall.Mkfifo(file, 0o600) },
		"a folder":     func(_ *testing.T, file string) error { return os.Mkdir(file, 0o700) },
	} {
		for kind, flow := range map[string]string{"declared": outputsFlow("1"), "commit": commitFlow("")} {
			t.Run(name+" "+kind, func(t *testing.T) {
				t.Parallel()

				rig := commitRig(t)
				rig.h.agents.result = func(request AgentRequest) agent.Result {
					rig.put(filepath.Join(rig.dir, "a.txt"), "one")
					assert.NoError(t, os.Remove(request.OutputFile))
					assert.NoError(t, replace(t, request.OutputFile))

					return exited
				}

				_, err := rig.run(t, flow, "Write to {{ .output_file }}\n")

				require.ErrorContains(t, err, "is not a regular file")
				assert.Equal(t, rig.head, rig.tip(t), "the engine commits nothing")
			})
		}
	}
}

func TestOutputFile_AFileOverTheLimitIsAProblemOfTheOutput(t *testing.T) {
	t.Parallel()

	for name, size := range map[string]int64{"at the limit": maxStreamBytes, "over the limit": maxStreamBytes + 1} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			rig.h.agents.result = func(request AgentRequest) agent.Result {
				text := `{"verdict":"approve"}`
				rig.put(request.OutputFile, text+strings.Repeat(" ", int(size)-len(text)))

				return exited
			}

			_, err := rig.run(t, outputsFlow("1"), "Write to {{ .output_file }}\n")

			if size <= maxStreamBytes {
				require.NoError(t, err)

				return
			}

			require.ErrorContains(t, err, "is larger than 4 MiB")
		})
	}
}

func TestOutputFile_AFolderWithContentAtItsNameLeavesTheNextTryAFile(t *testing.T) {
	t.Parallel()

	rig, calls := newAgentRig(t), 0
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		calls++
		if calls == 1 {
			assert.NoError(t, os.Remove(request.OutputFile))
			assert.NoError(t, os.Mkdir(request.OutputFile, 0o700))
			rig.put(filepath.Join(request.OutputFile, "inside"), "x")

			return exited
		}

		rig.put(request.OutputFile, `{"verdict":"approve"}`)

		return exited
	}

	_, err := rig.run(t, outputsFlow("2"), "Write to {{ .output_file }}\n")

	require.NoError(t, err)
	assert.Equal(t, 2, calls)
}
