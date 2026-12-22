package flow

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// strayFile is the file that an agent or a person leaves in the item folder with no commit.
const strayFile = "stray"

// folderGate is a gate over a real git folder. It refuses a folder with changes that are not committed, when it starts and when it runs, as the real gate does.
type folderGate struct {
	dir    string
	failed bool
	// afterFirstRead, when set, runs once, after the first read of the folder.
	afterFirstRead func()

	once          sync.Once
	submits, runs atomic.Int32
}

func (*folderGate) Key(context.Context, string, string, string, string, string) (GateKey, error) {
	return GateKey{}, nil
}

func (g *folderGate) State(ctx context.Context, _, _ string) (string, gatepkg.State, error) {
	state, err := g.read(ctx)

	if g.afterFirstRead != nil {
		g.once.Do(g.afterFirstRead)
	}

	return g.dir, state, err
}

func (g *folderGate) read(ctx context.Context) (gatepkg.State, error) {
	changes, err := proc.GroupCommand(ctx, "git", []string{"status", "--porcelain"}, g.dir).Output()
	if err != nil {
		return gatepkg.State{}, err
	}

	head, err := proc.GroupCommand(ctx, "git", []string{"rev-parse", "HEAD"}, g.dir).Output()

	return gatepkg.State{Head: strings.TrimSpace(string(head)), Tree: "tree", Clean: len(changes) == 0}, err
}

func (g *folderGate) clean(ctx context.Context) (gatepkg.State, error) {
	state, err := g.read(ctx)
	if err != nil {
		return state, err
	}

	return state, gatepkg.RequireClean(g.dir, state)
}

func (g *folderGate) Submit(ctx context.Context, _, _, _, _, _, _ string, _ model.Slot) (GateJob, error) {
	state, err := g.clean(ctx)
	if err != nil {
		return GateJob{}, err
	}

	return GateJob{ID: fmt.Sprintf("job-%d", g.submits.Add(1)), Head: state.Head}, nil
}

func (g *folderGate) Run(ctx context.Context, _, _, _ string, _ GateJob) (GateResult, error) {
	state, err := g.clean(ctx)
	if err != nil {
		return GateResult{}, err
	}

	g.runs.Add(1)

	return GateResult{Passed: !g.failed, Head: state.Head, Tree: state.Tree, Steps: commandStep(!g.failed)}, nil
}

// leave puts the stray file in dir. It runs in the goroutines of the engine, so a failure is an assertion that does not stop the test.
func leave(t *testing.T, dir string) {
	t.Helper()

	assert.NoError(t, os.WriteFile(filepath.Join(dir, strayFile), []byte("built\n"), 0o600))
}

// tidy removes the stray file from dir, as a person or an agent does.
func tidy(t *testing.T, dir string) {
	t.Helper()

	assert.NoError(t, os.Remove(filepath.Join(dir, strayFile)))
}

// folderPlay scripts the agents of a review loop over a real folder. No agent writes a commit message, so the engine commits nothing for it.
type folderPlay struct {
	// implement runs in the implement agent, and fix in the fix agent with the given number, from 1.
	implement func()
	fix       func(n int)
	// violations is the text that the flow gives the implementer as its violations.
	violations string
	// changes is the number of reviews that ask for changes before the reviews approve.
	changes int
	// afterFirstRead is the hook of the gate with the same name.
	afterFirstRead func()
}

// folderLoop is a review loop that ran over a real folder: the engine and the gate, the prompts of the fix and the review agents, and the heads that the reviews read.
type folderLoop struct {
	engine  *Engine
	gate    *folderGate
	fixes   []string
	reviews []string
	heads   []string
}

// folderValue is the result of the flow of a folderLoop.
type folderValue struct {
	Approved    bool   `json:"approved"`
	Exhausted   bool   `json:"exhausted"`
	Uncommitted string `json:"uncommitted"`
}

// playFolder runs the review loop of the library with two rounds over the folder of the rig.
func playFolder(t *testing.T, rig *agentRig, play folderPlay) (*folderLoop, ItemResult, error) {
	t.Helper()

	loop := &folderLoop{gate: &folderGate{dir: rig.dir, afterFirstRead: play.afterFirstRead}}
	rig.h.facts = func(string) model.Project { return model.Project{Source: rig.dir} }
	rig.h.commands.reply = gitReply(t, rig.dir)

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		switch {
		case strings.HasPrefix(request.Prompt, "IMPL") && play.implement != nil:
			play.implement()
		case strings.HasPrefix(request.Prompt, "FIX"):
			loop.fixes = append(loop.fixes, request.Prompt)
			play.fix(len(loop.fixes))
			rig.put(request.OutputFile, jsonText(map[string]string{"resolved": "[]", "wontfix": "[]"}))
		case strings.HasPrefix(request.Prompt, "REVIEW"):
			loop.reviews, loop.heads = append(loop.reviews, request.Prompt), append(loop.heads, rig.tip(t))

			verdict, findings := "approve", "[]"
			if len(loop.reviews) <= play.changes {
				verdict, findings = "changes", ledgerList(ledgerFinding("", "src/a.go", "the name is wrong"))
			}

			rig.put(request.OutputFile, jsonText(map[string]string{"verdict": verdict, "findings": findings, "open": "", "mechanism": "", "dependency": ""}))
		}

		return exited
	}

	implementer := `struct(session = impl.session, head_sha = impl.head_sha, rewrote = impl.rewrote, uncommitted = getattr(impl, "uncommitted", ""), violations = "` + play.violations + `")`
	file := writeFlow(t, strings.NewReplacer("%s", "", "(item, impl,", "(item, "+implementer+",",
		`"head": loop.head`, `"uncommitted": getattr(loop, "uncommitted", "")`).Replace(refusalFlow))
	for name, body := range map[string]string{"impl": "IMPL\n", "review": "REVIEW since={{ .since }}\nWrite to {{ .output_file }}\n", "fix": "FIX\n{{ .findings }}\n"} {
		require.NoError(t, os.MkdirAll(filepath.Join(filepath.Dir(file), "prompts"), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), "prompts", name+".md"), []byte(body), 0o600))
	}

	loop.engine = launchHostEngine(t, rig.h, loop.gate)
	result, err := runPipelineOf(loop.engine, testItem, file)

	return loop, result, err
}

func folderValueOf(t *testing.T, result ItemResult) folderValue {
	t.Helper()

	var value folderValue

	require.NoError(t, json.Unmarshal(result.Value, &value))

	return value
}

func TestDirtyFolder_AFixThatLeavesAnUntrackedFileGetsItBackAndOneGateJudgesTheCleanFolder(t *testing.T) {
	t.Parallel()

	rig := workRig(t, "src/a.go")
	work := rig.tip(t)

	loop, result, err := playFolder(t, rig, folderPlay{changes: 1, fix: func(n int) {
		if n > 1 {
			tidy(t, rig.dir)

			return
		}

		putUnder(t, rig.dir, "src/b.go", "x\n")
		gitIn(t, rig.dir, "add", "src/b.go")
		gitIn(t, rig.dir, "commit", "-q", "-m", "fix the name")
		leave(t, rig.dir)
	}})

	require.NoError(t, err)
	assert.True(t, folderValueOf(t, result).Approved)

	require.Len(t, loop.fixes, 2, "the file sends the agent back once")
	assert.Contains(t, loop.fixes[1], "The item folder has changes that are not committed:\n"+strayFile+"\n")

	fixed := rig.tip(t)
	assert.Equal(t, []string{work, fixed, fixed}, loop.heads, "no review runs between the two fixes")
	assert.Contains(t, loop.reviews[1], "since="+work+"\n", "the review after the clean-up reads the diff of both fixes")
	assert.EqualValues(t, 1, loop.gate.submits.Load())
	assert.EqualValues(t, 1, loop.gate.runs.Load())
}

func TestDirtyFolder_AnImplementerThatLeavesAnUntrackedFileGetsItBackBeforeAnyReview(t *testing.T) {
	t.Parallel()

	rig := workRig(t, "src/a.go")

	loop, result, err := playFolder(t, rig, folderPlay{
		implement:  func() { leave(t, rig.dir) },
		violations: "changed a read-only path",
		fix:        func(int) { tidy(t, rig.dir) },
	})

	require.NoError(t, err)
	assert.True(t, folderValueOf(t, result).Approved)
	require.Len(t, loop.fixes, 1)
	assert.Contains(t, loop.fixes[0], strayFile)
	assert.Contains(t, loop.fixes[0], "changed a read-only path", "the violations go with the file")
	assert.Len(t, loop.reviews, 2, "one scoped review and the full review")
	assert.EqualValues(t, 1, loop.gate.runs.Load())
}

func TestDirtyFolder_AReviewAfterACleanFixReadsTheDiffOfThatFixAlone(t *testing.T) {
	t.Parallel()

	rig := workRig(t, "src/a.go")

	loop, _, err := playFolder(t, rig, folderPlay{changes: 2, fix: func(n int) {
		gitIn(t, rig.dir, "commit", "-q", "--allow-empty", "-m", fmt.Sprintf("fix %d", n))
	}})

	require.NoError(t, err)
	require.Len(t, loop.reviews, 4, "three scoped reviews and the full review")
	assert.Contains(t, loop.reviews[1], "since="+loop.heads[0]+"\n")
	assert.Contains(t, loop.reviews[2], "since="+loop.heads[1]+"\n")
}

func TestDirtyFolder_AnAgentThatNeverCleansTheFolderEndsTheRoundsWithTheFileAndNoGate(t *testing.T) {
	t.Parallel()

	rig := workRig(t, "src/a.go")

	loop, result, err := playFolder(t, rig, folderPlay{changes: 1, fix: func(int) { leave(t, rig.dir) }})

	require.NoError(t, err)
	assert.Equal(t, folderValue{Exhausted: true, Uncommitted: strayFile}, folderValueOf(t, result))
	assert.Len(t, loop.fixes, 5, "the first review and five fixes are the six turns of two rounds")
	assert.Len(t, loop.reviews, 1)
	assert.Zero(t, loop.gate.submits.Load())
}

func TestDirtyFolder_TheExampleAsksTheOwnerWithTheFileThatNoFixCommitted(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "changes" })
	rig.setRound("fix_rounds", oneFixRound)

	plain := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		if strings.Contains(request.Prompt, fixMarker) {
			leave(t, rig.dir)
		}

		return plain(request)
	}

	done := pipelineInBackground(rig.h.engine(t), file)
	question := waitOn(t, ownerQuestion(t, rig.h))

	assert.Contains(t, question, "The item folder still has changes that are not committed. Rule on each path too: commit it, or remove it.\n"+strayFile)

	require.NoError(t, rig.h.client(t, testVersion).Reply(testItem, Reply{Text: "park all"}))
	receive(t, done)
}

// stripUncommitted removes the field uncommitted from every record of the store, as a build before the field wrote them, and returns the number of records it changed.
func stripUncommitted(t *testing.T, h *harness) int {
	t.Helper()

	db := sqlOf(t, h)

	rows, err := db.QueryContext(t.Context(), "SELECT rowid, output FROM operation_outputs WHERE output IS NOT NULL")
	require.NoError(t, err)

	old := map[int64]string{}

	for rows.Next() {
		var (
			id     int64
			stored string
		)

		require.NoError(t, rows.Scan(&id, &stored))

		raw, err := base64.StdEncoding.DecodeString(stored)
		if text := strings.ReplaceAll(string(raw), `,"uncommitted":""`, ""); err == nil && text != string(raw) {
			old[id] = base64.StdEncoding.EncodeToString([]byte(text))
		}
	}

	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())

	for id, text := range old {
		_, err := db.ExecContext(t.Context(), "UPDATE operation_outputs SET output = ? WHERE rowid = ?", text, id)
		require.NoError(t, err)
	}

	return len(old)
}

// The run has the records of a build before the change: no agent record has the field, and the refusal is the finished result of the gate.
func TestDirtyFolder_ARunOfTheBuildBeforeTheFieldReplaysItsAgentsAndRunsTheRefusedGate(t *testing.T) {
	t.Parallel()

	rig := workRig(t, "src/a.go")
	loop, _, err := playFolder(t, rig, folderPlay{changes: 1, fix: func(int) {}, afterFirstRead: func() { leave(t, rig.dir) }})

	require.ErrorIs(t, err, gatepkg.ErrTreeChanged)
	require.Positive(t, stripUncommitted(t, rig.h))
	tidy(t, rig.dir)

	result, err := resumeAndJoin(t, loop.engine, rig.h.client(t, testVersion))

	require.NoError(t, err)
	assert.True(t, folderValueOf(t, result).Approved)
	assert.Len(t, loop.fixes, 1, "the finished fix does not run again")
	assert.Len(t, loop.reviews, 3, "only the full review is new")
	assert.EqualValues(t, 1, loop.gate.runs.Load())
}

func TestUncommitted_ARecordWithNoFieldReadsAsAnEmptyList(t *testing.T) {
	t.Parallel()

	rig := commitRig(t)

	var broken atomic.Bool

	broken.Store(true)

	rig.h.commands.before = func(context.Context, CommandRequest) error {
		if broken.Load() {
			return errFake
		}

		return nil
	}

	engine := rig.h.engine(t)
	_, err := engine.RunFile(testItem, testProject, flowFile(t, uncommittedFlow(""), "go\n"), modeOff())
	require.ErrorIs(t, err, errFake)
	require.Positive(t, stripUncommitted(t, rig.h))

	broken.Store(false)

	_, err = resumeAndJoin(t, engine, rig.h.client(t, testVersion))

	require.NoError(t, err)
	assert.Equal(t, []string{"left []"}, rig.h.commands.ran())
}

// uncommittedFlow is an agent call with the extra arguments, and a command that shows the output uncommitted of the call between brackets.
func uncommittedFlow(extra string) string {
	return bodyFlow("a = " + agentCallText(extra) + "command(name = \"left\", run = [\"left\", \"[\" + a.uncommitted + \"]\"])\n")
}

// verdictFlow runs a gate with the arguments, then a command that shows the verdict.
func verdictFlow(t *testing.T, args string) string {
	t.Helper()

	return writeFlow(t, bodyFlow("g = gate("+args+"name = \"check\")\ncommand(name = \"after\", run = [\"after\", str(g.passed)])\n"))
}

// gateRows are the runs of the store that hold a gate or the build job of a gate.
func gateRows(t *testing.T, engine *Engine) []dbos.WorkflowStatus {
	t.Helper()

	rows, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterName(exclusiveName, hostJobName))
	require.NoError(t, err)

	return rows
}

// onBuildHost makes the project of the harness build on the host.
func onBuildHost(h *harness, host string) {
	h.facts = func(string) model.Project { return model.Project{BuildHost: host} }
}

func TestDirtyFolder_AGateOfADirtyFolderIsRefusedBeforeAnyQueueAndAResumeRunsItAfterTheRepair(t *testing.T) {
	t.Parallel()

	for name, host := range map[string]string{"this machine": "", "a build host": "box"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir, _ := gitTree(t)
			h, gated := newHarness(t), &folderGate{dir: dir}
			onBuildHost(h, host)
			leave(t, dir)

			engine := launchHostEngine(t, h, gated)
			_, err := engine.RunFile(testItem, testProject, verdictFlow(t, ""), modeOff())

			require.ErrorIs(t, err, gatepkg.ErrTreeChanged)
			require.ErrorContains(t, err, dir+" has changes that are not committed")
			require.ErrorContains(t, err, "beehest resume "+testItem)
			assert.NotContains(t, err.Error(), "record the head", "the error starts with the refusal")
			assert.Empty(t, gateRows(t, engine), "the gate took no place in a queue")

			tidy(t, dir)

			_, err = resumeAndJoin(t, engine, h.client(t, testVersion))

			require.NoError(t, err)
			assert.EqualValues(t, 1, gated.runs.Load())
			assert.Equal(t, []string{"after True"}, h.commands.ran())
		})
	}
}

func TestDirtyFolder_AResumeRunsAGateWhoseRecordedResultIsTheRefusalOfTheFolder(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		host, args string
		ran        []string
	}{
		"a gate on this machine":  {"", "", []string{"after True"}},
		"a gate on a build host":  {"box", "", []string{"after True"}},
		"a gate of a run keyword": {"", `run = ["check-all"], `, []string{"check-all", "after True"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir, _ := gitTree(t)
			h, gated := newHarness(t), &folderGate{dir: dir, afterFirstRead: func() { leave(t, dir) }}
			onBuildHost(h, test.host)

			engine := launchHostEngine(t, h, gated)
			_, err := engine.RunFile(testItem, testProject, verdictFlow(t, test.args), modeOff())

			require.ErrorIs(t, err, gatepkg.ErrTreeChanged)
			require.NotEmpty(t, gateRows(t, engine))

			for _, row := range gateRows(t, engine) {
				require.Equal(t, dbos.WorkflowStatusSuccess, row.Status, "the store holds the refusal as a finished result")
			}

			tidy(t, dir)

			_, err = resumeAndJoin(t, engine, h.client(t, testVersion))

			require.NoError(t, err)
			assert.Equal(t, test.ran, h.commands.ran())
		})
	}
}

func TestDirtyFolder_AResumeKeepsTheVerdictOfAGateThatRan(t *testing.T) {
	t.Parallel()

	for name, failed := range map[string]bool{"green": false, "red": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir, _ := gitTree(t)
			h, gated := newHarness(t), &folderGate{dir: dir, failed: failed}
			onBuildHost(h, "box")

			var broken atomic.Bool

			broken.Store(true)

			h.commands.before = func(context.Context, CommandRequest) error {
				if broken.Load() {
					return errFake
				}

				return nil
			}

			engine := launchHostEngine(t, h, gated)
			_, err := engine.RunFile(testItem, testProject, verdictFlow(t, ""), modeOff())
			require.ErrorIs(t, err, errFake)

			broken.Store(false)

			_, err = resumeAndJoin(t, engine, h.client(t, testVersion))

			require.NoError(t, err)
			assert.EqualValues(t, 1, gated.runs.Load(), "the gate does not run again")
			assert.Equal(t, map[bool]string{false: "after True", true: "after False"}[failed], h.commands.ran()[0])
		})
	}
}

func TestEndedOnFolder_OnlyAGateWithTheRefusalOfTheFolder(t *testing.T) {
	t.Parallel()

	const refused = `{"failure":{"text":"t","kinds":["the tree is not the commit the gate judges"]}}`

	for name, test := range map[string]struct {
		kind   string
		output any
		want   bool
	}{
		"a gate that refused the folder":      {kindGate, refused, true},
		"a merge that refused the folder":     {kindMerge, refused, false},
		"a command that refused the folder":   {kindCommand, refused, false},
		"a gate with another failure":         {kindGate, `{"failure":{"text":"t","kinds":["other"]}}`, false},
		"a gate with a verdict":               {kindGate, `{"outputs":{"passed":false}}`, false},
		"a gate whose output is not JSON":     {kindGate, "text", false},
		"a gate whose output is not recorded": {kindGate, nil, false},
	} {
		input, err := json.Marshal(ExclusiveInput{Kind: test.kind})
		require.NoError(t, err)

		assert.Equal(t, test.want, endedOnFolder(dbos.WorkflowStatus{Input: string(input), Output: test.output}), name)
	}
}

func TestRefusedFolder_ReportsAResultItCannotReadAndReadsOnlyAFinishedGate(t *testing.T) {
	t.Parallel()

	client, err := OpenClient(t.Context(), newHarness(t).opts, ReleaseDeps{})
	require.NoError(t, err)
	require.NoError(t, client.Close())

	for _, name := range []string{exclusiveName, hostJobName} {
		_, err = client.refusedFolder(dbos.WorkflowStatus{ID: "gate-1", Name: name, Status: dbos.WorkflowStatusSuccess})
		require.ErrorContains(t, err, "read the result of gate-1")
	}

	for _, row := range []dbos.WorkflowStatus{
		{ID: "item-1", Name: itemName, Status: dbos.WorkflowStatusSuccess},
		{ID: "gate-1", Name: exclusiveName, Status: dbos.WorkflowStatusCancelled},
	} {
		refused, err := client.refusedFolder(row)
		require.NoError(t, err)
		assert.False(t, refused)
	}
}

func TestRefuseUncommitted_LeavesEveryOtherFolderToTheGate(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		change  func(h *harness, gated *folderGate, in *ExclusiveInput)
		refused bool
	}{
		"a folder with a change": {func(*harness, *folderGate, *ExclusiveInput) {}, true},
		"a gate of a commit":     {func(_ *harness, _ *folderGate, in *ExclusiveInput) { in.Request.At = gatedHead }, false},
		"a project with no repository": {func(h *harness, _ *folderGate, _ *ExclusiveInput) {
			h.repository = func(string) bool { return false }
		}, false},
		"a folder that cannot be made": {func(h *harness, gated *folderGate, in *ExclusiveInput) {
			h.trees, in.Request.TreeStart = &fakeTrees{dir: gated.dir, ensureErr: errFake}, gatedHead
		}, false},
		"a folder that cannot be read": {func(_ *harness, gated *folderGate, _ *ExclusiveInput) {
			gated.dir = filepath.Join(gated.dir, "none")
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir, _ := gitTree(t)
			h, gated := newHarness(t), &folderGate{dir: dir}
			in := ExclusiveInput{Kind: kindGate, Project: testProject, Item: testItem, Request: CommandRequest{Project: testProject, Item: testItem}}

			leave(t, dir)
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

	for name, test := range map[string]struct {
		before, writes map[string]string
		output, extra  string
		want           string
	}{
		"a clean folder":                         {},
		"a file of the step":                     {writes: map[string]string{strayFile: "x"}, want: strayFile},
		"an ignored file":                        {writes: map[string]string{"debug.log": "x"}},
		"a file from before the step":            {before: map[string]string{strayFile: "x"}, want: strayFile},
		"a file that the engine committed":       {writes: map[string]string{"a.txt": "x"}, output: goodOutput},
		"a file beside the commit of the engine": {before: map[string]string{strayFile: "x"}, writes: map[string]string{"a.txt": "x"}, output: goodOutput, want: strayFile},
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

func TestUncommitted_TheListHoldsTwentyPathsAndTheNumberOfTheOthers(t *testing.T) {
	t.Parallel()

	for count, last := range map[int]string{20: "f19", 21: "and 1 more"} {
		a, _ := commitArgs(t)
		for n := range count {
			require.NoError(t, os.WriteFile(filepath.Join(a.dir, fmt.Sprintf("f%02d", n)), nil, 0o600))
		}

		left, err := a.uncommitted(t.Context())

		require.NoError(t, err)

		lines := strings.Split(left, "\n")
		assert.Len(t, lines, count)
		assert.Equal(t, "f19", lines[19])
		assert.Equal(t, last, lines[len(lines)-1])
	}
}

func TestUncommitted_AStatusThatFailsFailsTheStep(t *testing.T) {
	t.Parallel()

	a, _ := commitArgs(t)
	inner := a.git
	a.git = failing(func(args []string) model.CommandResult { return inner.Run(t.Context(), args) }, "status")

	_, err := a.commitStep(t.Context(), map[string]any{})

	require.ErrorContains(t, err, "list the changes that are not committed")
}
