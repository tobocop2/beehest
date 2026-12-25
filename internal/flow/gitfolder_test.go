package flow

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeGitFolders answers each read with folder and records the reads and the folders that a run kept.
type fakeGitFolders struct {
	folder string

	mu    sync.Mutex
	reads int
	kept  []string
}

func (f *fakeGitFolders) GitFolder(string, string) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.reads++

	return f.folder
}

func (f *fakeGitFolders) KeepGitFolder(project, item, folder string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.kept = append(f.kept, project+" "+item+" "+folder)
}

// seen returns the number of reads and the kept folders.
func (f *fakeGitFolders) seen() (int, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.reads, append([]string{}, f.kept...)
}

func TestItemInput_TheGitFolderIsReadOnceAndOnlyForAProjectWithNoRepository(t *testing.T) {
	t.Parallel()

	folders := &fakeGitFolders{folder: "/main/.git"}
	plain := func(string) bool { return false }

	assert.Nil(t, ItemInput{}.withGitFolder(folders, func(string) bool { return true }).GitFolder, "a project with a repository has none")
	assert.Nil(t, ItemInput{}.withGitFolder(nil, plain).GitFolder)
	assert.Nil(t, ItemInput{}.withGitFolder(folders, nil).GitFolder)

	in := ItemInput{}.withGitFolder(folders, plain)
	require.NotNil(t, in.GitFolder)
	assert.Equal(t, "/main/.git", *in.GitFolder)

	folders.folder = "/other/.git"
	assert.Equal(t, "/main/.git", *in.withGitFolder(folders, plain).GitFolder, "a later pass keeps the folder of the run")

	reads, _ := folders.seen()
	assert.Equal(t, 1, reads)
}

func TestItemInput_AnEmptyGitFolderIsStoredAndAMissingOneStaysMissing(t *testing.T) {
	t.Parallel()

	plain := ItemInput{}.withGitFolder(&fakeGitFolders{}, func(string) bool { return false })

	raw, err := json.Marshal(plain)
	require.NoError(t, err)

	var stored, earlier ItemInput
	require.NoError(t, json.Unmarshal(raw, &stored))
	require.NoError(t, json.Unmarshal([]byte(`{"item":"1","project":"p"}`), &earlier))

	require.NotNil(t, stored.GitFolder, "the store tells a folder with no other git folder from a run of an earlier build")
	assert.Empty(t, *stored.GitFolder)
	assert.Nil(t, earlier.GitFolder)
}

func TestEngine_AResumedRunKeepsTheGitFolderOfItsStart(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		first gitFolders
		want  []string
	}{
		"the run stored its folder":      {first: &fakeGitFolders{folder: "/main/.git"}, want: []string{testProject + " " + testItem + " /main/.git"}},
		"the run is of an earlier build": {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := plainRig(t).h
			h.agents.hangAt = 1
			file := flowFile(t, agentFlow(""), "x")

			deps := h.deps()
			deps.GitFolders = tc.first

			stopCtx, stop := context.WithCancel(t.Context())
			defer stop()

			first, err := NewEngine(stopCtx, h.opts, deps)
			require.NoError(t, err)
			require.NoError(t, first.Launch())

			go func() { _, _ = first.RunFile(testItem, testProject, file, modeOff()) }() //nolint:errcheck // the stop of the engine ends the run

			waitOn(t, conditionOf(runOfEngine(t, first), func() bool { return len(h.agents.seen()) >= 1 }))
			stop()
			require.NoError(t, first.Shutdown(t.Context()))
			expireLease(h)

			h.agents.hangAt = 0
			later := &fakeGitFolders{folder: "/other/.git"}
			second := launchedWith(t, h, func(deps *Deps) { deps.GitFolders = later })

			_, err = second.RunFile(testItem, testProject, file, modeOff())
			require.NoError(t, err)

			reads, kept := later.seen()
			assert.Zero(t, reads, "a resume reads no file that a step can write")
			assert.Subset(t, kept, tc.want)
			assert.Len(t, kept, len(tc.want))
		})
	}
}

func TestRoundPass_EachStartOfAPassReadsTheGitFolderOfARunThatHasNone(t *testing.T) {
	t.Parallel()

	for name, start := range map[string]func(engine *Engine, in ItemInput) error{
		"the walk of one pass": func(engine *Engine, in ItemInput) error { return engine.runPass(in, 1) },
		"the end of the run before it": func(engine *Engine, in ItemInput) error {
			id, err := engine.seedPass(in.Item, 1)
			if err != nil {
				return err
			}

			return engine.chainPass(t.Context(), in, 0, 0, id)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, folders := roundOfNoRepository(t), &fakeGitFolders{folder: "/main/.git"}
			engine := launchedWith(t, h, func(deps *Deps) { deps.GitFolders = folders })

			in, err := pinnedInput(moduleChecker(t), testRound, testProject, writeFlow(t, "def main(item):\n    pass\n"), modeOff())
			require.NoError(t, err)
			require.NoError(t, start(engine, in))
			pollRunState(t, h.client(t, testVersion), passID(testRoundBase, 1, 1), runDone)

			reads, kept := folders.seen()
			assert.Equal(t, 1, reads)
			assert.Equal(t, []string{testProject + " " + testRound + " /main/.git"}, kept)
		})
	}
}
