package flow

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// violationOf runs a read-only call on the rig and returns the text of the one command that shows its violations.
func violationOf(t *testing.T, rig *agentRig) string {
	t.Helper()

	_, err := rig.run(t, readOnlyFlow("edits = False, "), "x")

	require.NoError(t, err)
	require.Len(t, rig.h.commands.ran(), 1)

	return rig.h.commands.ran()[0]
}

// addedRig is a tracked rig with one more file that is in the index with no content (git add -N), so it differs from HEAD before the call.
func addedRig(t *testing.T) (*agentRig, string) {
	t.Helper()

	rig, _ := trackedRig(t)
	added := filepath.Join(rig.dir, "b.txt")

	rig.put(added, "new")
	gitIn(t, rig.dir, "add", "-N", "b.txt")

	return rig, added
}

// conflictRig is a tracked rig whose merge stopped on a conflict in the tracked file, so the file is unmerged before the call.
func conflictRig(t *testing.T) (*agentRig, string) {
	t.Helper()

	rig, file := trackedRig(t)

	gitIn(t, rig.dir, "checkout", "-q", "-b", "side")
	rig.put(file, "side")
	gitIn(t, rig.dir, "commit", "-q", "-a", "-m", "side")
	gitIn(t, rig.dir, "checkout", "-q", "-")
	rig.put(file, "main")
	gitIn(t, rig.dir, "commit", "-q", "-a", "-m", "main")

	cmd := proc.GroupCommand(t.Context(), "git", []string{"merge", "side"}, rig.dir)
	cmd.Env = append(cmd.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")

	var exit interface{ ExitCode() int }

	require.ErrorAs(t, cmd.Run(), &exit, "the merge stops on the conflict")
	assert.Contains(t, gitIn(t, rig.dir, "status", "--porcelain"), "UU a.txt")

	return rig, file
}

func TestAgentStep_AReadOnlyCallThatLeavesAnIntentToAddFileAsItWasHasNoViolation(t *testing.T) {
	t.Parallel()

	rig, _ := addedRig(t)
	rig.reply("", exited)

	assert.Equal(t, "show ", violationOf(t, rig))
}

func TestAgentStep_AReadOnlyCallThatChangesAnIntentToAddFileHasAViolation(t *testing.T) {
	t.Parallel()

	rig, added := addedRig(t)
	rig.h.agents.result = func(AgentRequest) agent.Result {
		rig.put(added, "changed")

		return exited
	}

	assert.Contains(t, violationOf(t, rig), "changed the item folder")
}

func TestAgentStep_AReadOnlyCallThatLeavesAnUnmergedFileAsItWasHasNoViolation(t *testing.T) {
	t.Parallel()

	rig, _ := conflictRig(t)
	rig.reply("", exited)

	assert.Equal(t, "show ", violationOf(t, rig))
}

func TestAgentStep_AReadOnlyCallThatChangesAnUnmergedFileHasAViolation(t *testing.T) {
	t.Parallel()

	rig, file := conflictRig(t)
	rig.h.agents.result = func(AgentRequest) agent.Result {
		rig.put(file, "resolved by the agent")

		return exited
	}

	assert.Contains(t, violationOf(t, rig), "changed the item folder")
}

func TestAgentStep_AWriteOfTheModuleFillBeforeTheStartIsNotAChangeOfTheAgent(t *testing.T) {
	t.Parallel()

	rig, file := trackedRig(t)
	rig.h.agents.fill = func() { rig.put(file, "written by the fill") }
	rig.reply("", exited)

	assert.Equal(t, "show ", violationOf(t, rig), "the fill runs before the start of the tracked files is read")
}

func TestAgentStep_AWriteOfTheAgentAfterTheModuleFillIsAViolation(t *testing.T) {
	t.Parallel()

	rig, file := trackedRig(t)
	rig.h.agents.fill = func() { rig.put(file, "written by the fill") }
	rig.h.agents.result = func(AgentRequest) agent.Result {
		rig.put(file, "written by the agent")

		return exited
	}

	assert.Contains(t, violationOf(t, rig), "changed the item folder")
}

func TestAgentStep_AReadOnlyCallLeavesNoRefAndNoStashBehind(t *testing.T) {
	t.Parallel()

	refs := func(rig *agentRig) string {
		return gitIn(t, rig.dir, "for-each-ref", "--format=%(refname)") + "|" + gitIn(t, rig.dir, "stash", "list")
	}

	edits, _ := dirtyRig(t)
	edits.reply("", exited)

	_, err := edits.run(t, agentFlow(""), "x")
	require.NoError(t, err)

	readOnly, _ := dirtyRig(t)
	readOnly.reply("", exited)

	_, err = readOnly.run(t, readOnlyFlow("edits = False, "), "x")
	require.NoError(t, err)
	assert.Equal(t, refs(edits), refs(readOnly), "a call that may not edit leaves the same refs as a call that may, and no stash")
}

func TestAgentStep_AReadOnlyCallWithNoStartIsComparedWithHead(t *testing.T) {
	t.Parallel()

	dir, head := gitTree(t)
	a := agentArgs{dir: dir, git: engineGit(dir), startHead: head}

	for _, start := range []map[string]string{nil, {}} {
		changed, err := a.changedReadOnly(t.Context(), head, start)
		require.NoError(t, err)
		assert.False(t, changed, "a clean folder equals HEAD")
	}

	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one"), 0o600))
	gitIn(t, dir, "add", "a.txt")

	changed, err := a.changedReadOnly(t.Context(), head, nil)
	require.NoError(t, err)
	assert.True(t, changed, "a call with no start reads a changed tracked file as a change")

	start, err := dirtyTracked(t.Context(), a.git)
	require.NoError(t, err)

	changed, err = a.changedReadOnly(t.Context(), head, start)
	require.NoError(t, err)
	assert.False(t, changed, "the same file with the same content is the start")

	changed, err = a.changedReadOnly(t.Context(), "other", start)
	require.NoError(t, err)
	assert.True(t, changed, "a moved head is a change")
}

func TestAgentStep_AGitCallThatFailsInTheReadOnlyCheckFailsItWithTheWordsOfTheCall(t *testing.T) {
	t.Parallel()

	dir, head := gitTree(t)
	inner := engineGit(dir)
	run := func(args []string) model.CommandResult { return inner.Run(t.Context(), args) }

	for _, word := range []string{"diff", "--show-toplevel"} {
		a := agentArgs{dir: dir, git: failing(run, word), startHead: head}

		changed, err := a.changedReadOnly(t.Context(), head, nil)

		require.ErrorContains(t, err, "read the tracked changes of the item folder")
		assert.False(t, changed)
	}
}

func TestEngine_TheStartOfTheTrackedFilesIsReadOnlyForACallWithEditsOffAndOnlyInAFolderWithAHistory(t *testing.T) {
	t.Parallel()

	dir, _ := gitTree(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("earlier"), 0o600))
	gitIn(t, dir, "add", "a.txt")

	read := func(configure func(*harness), in PhaseInput) (map[string]string, bool) {
		h := newHarness(t)
		h.trees = &fakeTrees{dir: dir}
		configure(h)

		var request AgentRequest

		got := h.engine(t).trackStart(t.Context(), in, &request)
		if request.Prepared == nil {
			return nil, false
		}

		request.Prepared(t.Context())

		return got().files(), true
	}

	_, set := read(func(*harness) {}, PhaseInput{Project: testProject, Item: testItem})
	assert.False(t, set, "a call that may edit reads no start")

	files, set := read(func(*harness) {}, PhaseInput{Project: testProject, Item: testItem, NoEdits: true})
	assert.True(t, set)
	assert.Len(t, files, 1)
	assert.Contains(t, files, "a.txt")

	files, _ = read(func(h *harness) { h.repository = func(string) bool { return false } }, PhaseInput{Project: testProject, Item: testItem, NoEdits: true})
	assert.Empty(t, files, "a plain folder has no history to compare with")

	files, _ = read(func(h *harness) { h.trees.dir = "" }, PhaseInput{Project: testProject, Item: testItem, NoEdits: true})
	assert.Empty(t, files, "a folder that is not found has no tracked file")

	files, _ = read(func(h *harness) { h.trees.ensureErr = errors.New("no folder") }, PhaseInput{Project: testProject, Item: testItem, NoEdits: true})
	assert.Nil(t, files, "a read that fails leaves no start, and the call is compared with HEAD")

	carried := &TrackedStart{Files: map[string]string{"carried.txt": "hash"}}

	files, _ = read(func(*harness) {}, PhaseInput{Project: testProject, Item: testItem, NoEdits: true, StartTracked: carried})
	assert.Equal(t, carried.Files, files, "a later try carries the start of the first try and reads the folder no more")

	files, _ = read(func(*harness) {}, PhaseInput{Project: testProject, Item: testItem, NoEdits: true, StartTracked: &TrackedStart{}})
	assert.Empty(t, files, "a carried start with no file is a start too: the folder is not read again")
}
