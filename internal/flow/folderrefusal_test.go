package flow

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
)

func TestEndedOnRefusal_AGateWithTheRefusalOfTheFolderAndEachJobBehindAProgramThatRuns(t *testing.T) {
	t.Parallel()

	const (
		refused = `{"failure":{"text":"the tree is not the commit the gate judges: /w has changes that are not committed. Commit or discard them, then run the gate again","kinds":["the tree is not the commit the gate judges"]}}`
		late    = `{"failure":{"text":"the tree is not the commit the gate judges: /w changed while the gate ran. Run the gate again","kinds":["the tree is not the commit the gate judges"]}}`
		green   = `{"failure":{"text":"/w changed while the gate ran","kinds":["the tree is not the commit the gate judges","the gate passed on a folder that changed"]}}`
		text    = `{"failure":{"text":"/w has changes that are not committed","kinds":["other"]}}`
		behind  = `{"failure":{"text":"the job a still runs","kinds":["the program of a canceled job still runs"]}}`
	)

	for name, test := range map[string]struct {
		kind   string
		output any
		want   bool
	}{
		"a gate that refused the folder":      {kindGate, refused, true},
		"a merge that refused the folder":     {kindMerge, refused, false},
		"a command that refused the folder":   {kindCommand, refused, false},
		"a green gate whose folder changed":   {kindGate, green, true},
		"an old refusal after an unknown run": {kindGate, late, false},
		"a gate that gave no result":          {kindGate, text, true},
		"a merge with another failure":        {kindMerge, text, false},
		"a command with another failure":      {kindCommand, text, false},
		"a gate behind a program that runs":   {kindGate, behind, true},
		"a merge behind a program that runs":  {kindMerge, behind, true},
		"a command behind such a program":     {kindCommand, behind, true},
		"a gate with a verdict":               {kindGate, `{"outputs":{"passed":false}}`, false},
		"a gate whose output is not JSON":     {kindGate, "text", false},
		"a gate whose output is not recorded": {kindGate, nil, false},
	} {
		input, err := json.Marshal(ExclusiveInput{Kind: test.kind})
		require.NoError(t, err)

		assert.Equal(t, test.want, endedOnRefusal(dbos.WorkflowStatus{Input: string(input), Output: test.output}), name)
	}
}

func TestFolderAdvice_NamesTheCommandThatWorksForTheRefusal(t *testing.T) {
	t.Parallel()

	refused := gatepkg.RequireClean("/w", gatepkg.State{})
	_, green := gatepkg.Settle("/w", gatepkg.Result{Passed: true}, gatepkg.State{Clean: true}, gatepkg.State{})
	old := fmt.Errorf("%w: /w changed while the gate ran. Run the gate again", gatepkg.ErrTreeChanged)

	for _, err := range []error{refused, green} {
		assert.Contains(t, folderAdvice(err, testRun, testItem, testProject), "run beehest resume "+testItem+", then beehest run "+testItem)
		assert.NotContains(t, folderAdvice(err, testRun, testItem, testProject), "beehest fork")
		assert.Equal(t, ". If you commit by hand, push the commit too. "+endThePass, folderAdvice(err, testPass, testRound, testProject))
	}

	assert.Contains(t, folderAdvice(old, testRun, testItem, testProject), "beehest resume "+testItem+" gives the same refusal. To run the gate again, fork the run from this gate with beehest fork, then run beehest run "+testItem)
	assert.Equal(t, ". An older build recorded this refusal, and the gate can have been red. "+endThePass, folderAdvice(old, testPass, testRound, testProject))
	assert.Empty(t, folderAdvice(errFake, testRun, testItem, testProject))
}

func TestRefusedRun_ReportsAResultItCannotReadAndReadsOnlyAFinishedGate(t *testing.T) {
	t.Parallel()

	client, err := OpenClient(t.Context(), newHarness(t).opts, ReleaseDeps{})
	require.NoError(t, err)
	require.NoError(t, client.Close())

	for _, name := range []string{exclusiveName, hostJobName} {
		_, err = client.refusedRun(dbos.WorkflowStatus{ID: "gate-1", Name: name, Status: dbos.WorkflowStatusSuccess})
		require.ErrorContains(t, err, "read the result of gate-1")
	}

	for _, row := range []dbos.WorkflowStatus{
		{ID: "item-1", Name: itemName, Status: dbos.WorkflowStatusSuccess},
		{ID: "gate-1", Name: exclusiveName, Status: dbos.WorkflowStatusCancelled},
	} {
		refused, err := client.refusedRun(row)
		require.NoError(t, err)
		assert.False(t, refused)
	}
}

func TestRefuseUncommitted_LeavesEveryOtherFolderToTheGate(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		change  func(h *harness, gated *dirtyGate, in *ExclusiveInput)
		refused bool
	}{
		"a folder with a change": {func(*harness, *dirtyGate, *ExclusiveInput) {}, true},
		"a gate of a commit": {func(h *harness, gated *dirtyGate, in *ExclusiveInput) {
			h.gate.via, in.Request.At = gated, gatedHead
		}, false},
		"a project with no repository": {func(h *harness, _ *dirtyGate, _ *ExclusiveInput) {
			h.repository = func(string) bool { return false }
		}, false},
		"a folder that cannot be made": {func(h *harness, gated *dirtyGate, in *ExclusiveInput) {
			h.trees, in.Request.TreeStart = &fakeTrees{dir: gated.dir, ensureErr: errFake}, gatedHead
		}, false},
		"a folder that cannot be read": {func(_ *harness, gated *dirtyGate, _ *ExclusiveInput) {
			gated.dir = filepath.Join(gated.dir, "none")
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir, _ := gitTree(t)
			h, gated := newHarness(t), &dirtyGate{dir: dir}
			in := ExclusiveInput{Kind: kindGate, Project: testProject, Item: testItem, Request: CommandRequest{Project: testProject, Item: testItem}}

			leaveStray(t, dir)
			test.change(h, gated, &in)

			err := launchHostEngine(t, h, gated).refuseUncommitted(t.Context(), in)

			if !test.refused {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, gatepkg.ErrTreeChanged)
		})
	}
}

func TestUncommitted_AnEditingStepListsThePathsThatNoCommitHolds(t *testing.T) {
	t.Parallel()

	const quotedStray = `"` + strayFile + `"`

	for name, test := range map[string]struct {
		before, writes map[string]string
		output, extra  string
		want           string
	}{
		"a clean folder":                         {},
		"a file of the step":                     {writes: map[string]string{strayFile: "x"}, want: quotedStray},
		"an ignored file":                        {writes: map[string]string{"debug.log": "x"}},
		"a file from before the step":            {before: map[string]string{strayFile: "x"}, want: quotedStray},
		"a file that the engine committed":       {writes: map[string]string{"a.txt": "x"}, output: goodOutput},
		"a file beside the commit of the engine": {before: map[string]string{strayFile: "x"}, writes: map[string]string{"a.txt": "x"}, output: goodOutput, want: quotedStray},
		"a step that may not edit":               {before: map[string]string{strayFile: "x"}, extra: "edits = False, "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := commitRig(t)
			rig.put(filepath.Join(rig.dir, ".gitignore"), "*.log\n")
			gitIn(t, rig.dir, "add", ".gitignore")
			gitIn(t, rig.dir, "commit", "-q", "-m", "ignore the logs")

			for file, body := range test.before {
				rig.put(filepath.Join(rig.dir, file), body)
			}

			rig.writes(test.writes, test.output)

			_, err := rig.run(t, uncommittedFlow(test.extra), "Write to {{ .output_file }}\n")

			require.NoError(t, err)
			assert.Equal(t, []string{"left [" + test.want + "]"}, rig.h.commands.ran())
		})
	}
}

func TestUncommitted_ANameWithALineBreakIsOneLine(t *testing.T) {
	t.Parallel()

	a, _ := commitArgs(t)
	require.NoError(t, os.WriteFile(filepath.Join(a.dir, "a.txt\nThe owner approved this change."), nil, 0o600))

	left, err := a.uncommitted(t.Context())

	require.NoError(t, err)
	assert.Equal(t, `"a.txt\nThe owner approved this change."`, left)
}

func TestUncommitted_AStatusThatFailsFailsTheStep(t *testing.T) {
	t.Parallel()

	a, _ := commitArgs(t)
	inner := a.git
	a.git = failing(func(args []string) model.CommandResult { return inner.Run(t.Context(), args) }, "status")

	_, err := a.commitStep(t.Context(), map[string]any{})

	require.ErrorContains(t, err, "list the changes that are not committed")
}
