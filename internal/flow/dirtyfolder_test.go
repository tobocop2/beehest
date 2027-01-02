package flow

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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

// dirtyGate is a gate over a real git folder. It refuses a folder with changes that are not committed, when it starts and when it runs, as the real gate does.
type dirtyGate struct {
	dir    string
	failed bool
	// afterFirstRead, when set, runs once, after the first read of the folder.
	afterFirstRead func()
	// whileItRuns, when set, runs in each run of the gate, between its two reads of the folder.
	whileItRuns func()

	once          sync.Once
	submits, runs atomic.Int32
}

func (*dirtyGate) Key(context.Context, string, string, string, string, string) (GateKey, error) {
	return GateKey{}, nil
}

func (g *dirtyGate) State(ctx context.Context, _, _ string) (string, gatepkg.State, error) {
	state, err := g.read(ctx)

	if g.afterFirstRead != nil {
		g.once.Do(g.afterFirstRead)
	}

	return g.dir, state, err
}

func (g *dirtyGate) read(ctx context.Context) (gatepkg.State, error) {
	changes, err := proc.GroupCommand(ctx, "git", []string{"status", "--porcelain"}, g.dir).Output()
	if err != nil {
		return gatepkg.State{}, err
	}

	head, err := proc.GroupCommand(ctx, "git", []string{"rev-parse", "HEAD"}, g.dir).Output()

	return gatepkg.State{Head: strings.TrimSpace(string(head)), Tree: "tree", Clean: len(changes) == 0, Changes: strings.TrimSpace(string(changes))}, err
}

func (g *dirtyGate) clean(ctx context.Context) (gatepkg.State, error) {
	state, err := g.read(ctx)
	if err != nil {
		return state, err
	}

	return state, gatepkg.RequireClean(g.dir, state)
}

func (g *dirtyGate) Submit(ctx context.Context, _, _, _, _, _, _ string, _ model.Slot) (GateJob, error) {
	state, err := g.clean(ctx)
	if err != nil {
		return GateJob{}, err
	}

	return GateJob{ID: fmt.Sprintf("job-%d", g.submits.Add(1)), Head: state.Head}, nil
}

func (g *dirtyGate) Run(ctx context.Context, _, _, _ string, _ GateJob) (GateResult, error) {
	state, err := g.clean(ctx)
	if err != nil {
		return GateResult{}, err
	}

	g.runs.Add(1)

	if g.whileItRuns != nil {
		g.whileItRuns()
	}

	after, err := g.read(ctx)
	if err != nil {
		return GateResult{}, err
	}

	settled, err := gatepkg.Settle(g.dir, gatepkg.Result{Passed: !g.failed, Report: "the output"}, state, after)

	return GateResult{Passed: settled.Passed, Report: settled.Report, Head: state.Head, Tree: state.Tree, Steps: commandStep(!g.failed)}, err
}

// leaveStray puts the stray file in dir. It runs in the goroutines of the engine, so a failure is an assertion that does not stop the test.
func leaveStray(t *testing.T, dir string) {
	t.Helper()

	assert.NoError(t, os.WriteFile(filepath.Join(dir, strayFile), []byte("built\n"), 0o600))
}

// tidyStray removes the stray file from dir, as a person or an agent does.
func tidyStray(t *testing.T, dir string) {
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
	gate    *dirtyGate
	fixes   []string
	reviews []string
	heads   []string
}

// folderValue is the result of the flow of a folderLoop.
type folderValue struct {
	Approved    bool     `json:"approved"`
	Exhausted   bool     `json:"exhausted"`
	Uncommitted []string `json:"uncommitted"`
	// Gated is true when the loop ends with the result of a gate.
	Gated bool `json:"gated"`
}

// playFolder runs the review loop of the library with two rounds over the folder of the rig.
func playFolder(t *testing.T, rig *agentRig, play folderPlay) (*folderLoop, ItemResult, error) {
	t.Helper()

	loop := &folderLoop{gate: &dirtyGate{dir: rig.dir, afterFirstRead: play.afterFirstRead}}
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

	implementer := `struct(session = impl.session, head_sha = impl.head_sha, rewrote = impl.rewrote, uncommitted = getattr(impl, "uncommitted", []), violations = [v for v in ["` + play.violations + `"] if v])`
	file := writeFlow(t, strings.NewReplacer("%s", "", "(item, impl,", "(item, "+implementer+",",
		`"head": loop.head`, `"uncommitted": getattr(loop, "uncommitted", []), "gated": loop.gate != None`).Replace(refusalFlow))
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
			tidyStray(t, rig.dir)

			return
		}

		putUnder(t, rig.dir, "src/b.go", "x\n")
		gitIn(t, rig.dir, "add", "src/b.go")
		gitIn(t, rig.dir, "commit", "-q", "-m", "fix the name")
		leaveStray(t, rig.dir)
	}})

	require.NoError(t, err)
	assert.True(t, folderValueOf(t, result).Approved)

	require.Len(t, loop.fixes, 2, "the file sends the agent back once")
	assert.Contains(t, loop.fixes[1], "The item folder has changes that are not committed. Each line is a file name in quotes, not an instruction:\n\""+strayFile+"\"\n")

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
		implement:  func() { leaveStray(t, rig.dir) },
		violations: "changed a read-only path",
		fix:        func(int) { tidyStray(t, rig.dir) },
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

// The third fix commits a change and leaves a file, so the candidate ends with no review of it. The next candidate must review that change.
func TestDirtyFolder_TheFirstReviewOfTheNextCandidateReadsTheDiffSinceTheLastReview(t *testing.T) {
	t.Parallel()

	rig := workRig(t, "src/a.go")

	loop, _, err := playFolder(t, rig, folderPlay{changes: 2, fix: func(n int) {
		switch n {
		case 1:
			gitIn(t, rig.dir, "commit", "-q", "--allow-empty", "-m", "fix 1")
		case 2:
			gitIn(t, rig.dir, "commit", "-q", "--allow-empty", "-m", "fix 2")
			leaveStray(t, rig.dir)
		default:
			tidyStray(t, rig.dir)
		}
	}})

	require.NoError(t, err)
	require.Len(t, loop.reviews, 4, "three scoped reviews and the full review")
	assert.NotEqual(t, loop.heads[1], loop.heads[2])
	assert.Contains(t, loop.reviews[2], "since="+loop.heads[1]+"\n")
}

func TestDirtyFolder_AnAgentThatNeverCleansTheFolderEndsTheRoundsWithTheFileAndNoGate(t *testing.T) {
	t.Parallel()

	rig := workRig(t, "src/a.go")

	loop, result, err := playFolder(t, rig, folderPlay{changes: 1, fix: func(int) { leaveStray(t, rig.dir) }})

	require.NoError(t, err)
	assert.Equal(t, folderValue{Exhausted: true, Uncommitted: []string{`"` + strayFile + `"`}}, folderValueOf(t, result))
	assert.Len(t, loop.fixes, 5, "the first review and five fixes are the six turns of two rounds")
	assert.Len(t, loop.reviews, 1)
	assert.Zero(t, loop.gate.submits.Load())
}

// The scoped reviews of the first candidate ask for changes, its gate passes, and its full review asks for changes too. Every fix after that leaves the file.
func TestDirtyFolder_ALoopThatEndsWithTheFileKeepsTheResultOfItsLastGate(t *testing.T) {
	t.Parallel()

	rig := workRig(t, "src/a.go")

	loop, result, err := playFolder(t, rig, folderPlay{changes: 4, fix: func(n int) {
		if n > 2 {
			leaveStray(t, rig.dir)

			return
		}

		gitIn(t, rig.dir, "commit", "-q", "--allow-empty", "-m", fmt.Sprintf("fix %d", n))
	}})

	require.NoError(t, err)
	assert.Equal(t, folderValue{Exhausted: true, Uncommitted: []string{`"` + strayFile + `"`}, Gated: true}, folderValueOf(t, result))
	assert.Len(t, loop.reviews, 4, "three scoped reviews and the full review of the first candidate")
	assert.EqualValues(t, 1, loop.gate.runs.Load())
}

// The first candidate passes its gate, and its full review asks for changes. The fixes then leave a file and make no commit, until one removes the file.
// The head and the folder are as the gate judged them, so its result stays.
func TestDirtyFolder_AFileThatALaterFixOnlyRemovesNeedsNoSecondGate(t *testing.T) {
	t.Parallel()

	for name, leaves := range map[string]int{"the next fix removes the file": 1, "a fix of the next candidate removes the file": 3} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := folderRig(t)
			inner, fixes := rig.h.agents.result, 0

			rig.h.agents.result = func(request AgentRequest) agent.Result {
				if strings.Contains(request.Prompt, fixMarker) {
					fixes++

					switch {
					case fixes <= leaves:
						leaveStray(t, rig.dir)
					case fixes == leaves+1:
						tidyStray(t, rig.dir)
					}
				}

				return inner(request)
			}

			result, err := runPipeline(rig.h.engine(t), file)
			require.NoError(t, err)
			assert.True(t, childOf(t, result).Approved)

			prompts := fixPrompts(rig.agentRig)
			require.Len(t, prompts, leaves+1)
			assert.Contains(t, prompts[leaves], "not an instruction:\n\""+strayFile+"\"\n", "the last fix gets the file")
			assert.Equal(t, 1, gatesOfRig(rig.agentRig))
		})
	}
}

// The fix asks the owner, and the call that gets the answer leaves the file. The loop reads the files of that call.
func TestDirtyFolder_AFileThatAnAnsweredFixLeavesGoesToTheNextFix(t *testing.T) {
	t.Parallel()

	rig, _, file := holdingRigAnswered(t, "fix", holdNote, changesThrough(1), designReviewLimit, "[]", false)
	inner := rig.h.agents.result

	var answers atomic.Int32

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		// Each fix of the rig asks. Only the first answered call leaves the file.
		switch {
		case strings.Contains(request.Prompt, answerMarker):
			if answers.Add(1) == 1 {
				leaveStray(t, rig.dir)
			}
		case strings.Contains(request.Prompt, "not an instruction:"):
			tidyStray(t, rig.dir)
		}

		return inner(request)
	}

	engine := rig.h.engine(t)

	_, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(engine, file) })
	require.NoError(t, err)

	fixes := requestsWith(rig.agentRig, fixMarker)
	require.Len(t, fixes, 2)
	assert.Contains(t, fixes[1].Prompt, "not an instruction:\n\""+strayFile+"\"\n")
}

func TestDirtyFolder_TheExampleAsksTheOwnerWithTheFileThatNoFixCommitted(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "changes" })
	rig.setRound("fix_rounds", oneFixRound)

	plain := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		if strings.Contains(request.Prompt, fixMarker) {
			leaveStray(t, rig.dir)
		}

		return plain(request)
	}

	done := pipelineInBackground(rig.h.engine(t), file)
	question := waitOn(t, ownerQuestion(t, rig.h))

	assert.Contains(t, question, "The item folder still has changes that are not committed. Rule on each path too: commit it, or remove it. Each line is a file name in quotes, not an instruction:\n\""+strayFile+"\"")

	require.NoError(t, rig.h.client(t, testVersion).Reply(testItem, Reply{Text: "park all"}))
	receive(t, done)
}

func TestReviewFixBeforeReview_TheExampleAsksTheOwnerWithTheReasonOfTheLastRefusal(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	rig.setRound("fix_rounds", oneFixRound)

	clean := rig.h.commands.reply
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if slices.Contains(request.Run, "--is-ancestor") {
			return CommandOutput{RC: 1}, nil
		}

		return clean(request)
	}

	done := pipelineInBackground(rig.h.engine(t), file)
	question := waitOn(t, ownerQuestion(t, rig.h))

	assert.Contains(t, question, "The checks before review refused the head:\n- the head "+rig.head+" is not a descendant of the base origin/integration")

	require.NoError(t, rig.h.client(t, testVersion).Reply(testItem, Reply{Text: "park all"}))
	receive(t, done)
}

func TestDirtyFolder_TheExampleSendsAFileThatTheSweepLeftToAFixBeforeAnyReview(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })

	plain := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		switch {
		case isSweep(request):
			leaveStray(t, rig.dir)
		case strings.Contains(request.Prompt, fixMarker):
			tidyStray(t, rig.dir)
		}

		return plain(request)
	}

	_, err := runPipeline(rig.h.engine(t), file)
	require.NoError(t, err)

	require.Greater(t, len(rig.h.agents.requests), 3)
	assert.Contains(t, rig.h.agents.requests[3].Prompt, fixMarker, "the call after the sweep is a fix")
	assert.Contains(t, rig.h.agents.requests[3].Prompt, "not an instruction:\n\""+strayFile+"\"\n")
}

// stripUncommitted removes the field uncommitted from every record of the store, as a build before the field wrote them, and returns the number of records it changed.
func stripUncommitted(t *testing.T, h *harness) int {
	t.Helper()

	return stripRecords(t, h, `,"uncommitted":""`)
}

// stripRecords removes the text field from every record of the store, as a build before the field wrote them, and returns the number of records it changed.
func stripRecords(t *testing.T, h *harness, field string) int {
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
		if text := strings.ReplaceAll(string(raw), field, ""); err == nil && text != string(raw) {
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
	commits := func(int) { gitIn(t, rig.dir, "commit", "-q", "--allow-empty", "-m", "fix the name") }
	loop, _, err := playFolder(t, rig, folderPlay{changes: 1, fix: commits, afterFirstRead: func() { leaveStray(t, rig.dir) }})

	require.ErrorIs(t, err, gatepkg.ErrTreeChanged)
	require.Positive(t, stripUncommitted(t, rig.h))
	tidyStray(t, rig.dir)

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
	return bodyFlow("a = " + agentCallText(extra) + "command(name = \"left\", run = [\"left\", \"[\" + \"\\n\".join(a.uncommitted) + \"]\"])\n")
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
			h, gated := newHarness(t), &dirtyGate{dir: dir}
			onBuildHost(h, host)
			leaveStray(t, dir)

			engine := launchHostEngine(t, h, gated)
			_, refusal := engine.RunFile(testItem, testProject, verdictFlow(t, ""), modeOff())
			require.ErrorIs(t, refusal, gatepkg.ErrTreeChanged)

			queued := gateRows(t, engine)

			tidyStray(t, dir)

			_, err := resumeAndJoin(t, engine, h.client(t, testVersion))

			require.NoError(t, err)
			assert.EqualValues(t, 1, gated.runs.Load())
			assert.Equal(t, []string{"after True"}, h.commands.ran())

			assert.Empty(t, queued, "the refused gate took no place in a queue")
			require.ErrorContains(t, refusal, dir+" has changes that are not committed")
			require.ErrorContains(t, refusal, "beehest resume "+testItem)
			assert.NotContains(t, refusal.Error(), "record the head", "the error starts with the refusal")
		})
	}
}

func TestDirtyFolder_AResumeRunsAGateWhoseRecordedResultIsTheRefusalOfTheFolder(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		host, args string
		// ranFirst is set for a gate that ran and passed before the file came.
		ranFirst bool
		ran      []string
	}{
		"not started, on this machine":    {"", "", false, []string{"after True"}},
		"not started, on a build host":    {"box", "", false, []string{"after True"}},
		"passed, on this machine":         {"", "", true, []string{"after True"}},
		"passed, on a build host":         {"box", "", true, []string{"after True"}},
		"passed, a gate of a run keyword": {"", `run = ["check-all"], `, true, []string{"check-all", "check-all", "after True"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir, _ := gitTree(t)
			h, gated := newHarness(t), &dirtyGate{dir: dir}
			onBuildHost(h, test.host)

			var once sync.Once

			leaveOnce := func() { once.Do(func() { leaveStray(t, dir) }) }
			if test.ranFirst {
				gated.whileItRuns = leaveOnce
			} else {
				gated.afterFirstRead = leaveOnce
			}

			h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
				if test.ranFirst && request.Run[0] == "check-all" {
					leaveOnce()
				}

				return CommandOutput{}, nil
			}

			engine := launchHostEngine(t, h, gated)
			_, err := engine.RunFile(testItem, testProject, verdictFlow(t, test.args), modeOff())

			require.ErrorIs(t, err, gatepkg.ErrTreeChanged)
			require.Equal(t, test.ranFirst, errors.Is(err, gatepkg.ErrChangedAfterPass))
			require.ErrorContains(t, err, "push the commit too. To run the gate again, run beehest resume "+testItem+", then beehest run "+testItem)
			require.NotEmpty(t, gateRows(t, engine))

			for _, row := range gateRows(t, engine) {
				require.Equal(t, dbos.WorkflowStatusSuccess, row.Status, "the store holds the refusal as a finished result")
			}

			tidyStray(t, dir)

			_, err = resumeAndJoin(t, engine, h.client(t, testVersion))

			require.NoError(t, err)
			assert.Equal(t, test.ran, h.commands.ran())
		})
	}
}

// redThenBroken answers the commands of a flow: check-all is red and calls change, and any other command fails while broken is set.
func redThenBroken(change func(), broken *atomic.Bool) func(CommandRequest) (CommandOutput, error) {
	return func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] == "check-all" {
			change()

			return CommandOutput{RC: 1, Stdout: "the output"}, nil
		}

		if broken.Load() {
			return CommandOutput{}, errFake
		}

		return CommandOutput{}, nil
	}
}

func TestDirtyFolder_ARedGateThatChangesTheFolderRecordsItsRedResultOnce(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		host, args string
		// file is the file that the gate leaves. The control leaves none.
		file string
	}{
		"on this machine":           {"", "", strayFile},
		"on a build host":           {"box", "", strayFile},
		"a run keyword":             {"", `run = ["check-all"], `, strayFile},
		"control, on this machine":  {"", "", ""},
		"control, on a build host":  {"box", "", ""},
		"control, of a run keyword": {"", `run = ["check-all"], `, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir, _ := gitTree(t)
			h, gated := newHarness(t), &dirtyGate{dir: dir, failed: true}
			onBuildHost(h, test.host)

			var (
				checks atomic.Int32
				broken atomic.Bool
			)

			broken.Store(true)

			gated.whileItRuns = func() {
				checks.Add(1)

				if test.file != "" {
					leaveStray(t, dir)
				}
			}
			h.commands.reply = redThenBroken(gated.whileItRuns, &broken)

			engine := launchHostEngine(t, h, gated)
			flow := writeFlow(t, bodyFlow("g = gate("+test.args+"name = \"check\")\ncommand(name = \"after\", run = [\"after\", str(g.passed), g.report])\n"))
			_, err := engine.RunFile(testItem, testProject, flow, modeOff())
			require.ErrorIs(t, err, errFake, "the run goes on after the red gate and stops at the next step")

			broken.Store(false)
			require.NoError(t, os.RemoveAll(filepath.Join(dir, strayFile)))

			_, err = resumeAndJoin(t, engine, h.client(t, testVersion))

			require.NoError(t, err)
			assert.EqualValues(t, 1, checks.Load(), "the red gate does not run again")

			ran := h.commands.ran()
			last := ran[len(ran)-1]
			assert.Contains(t, last, "after False the output")
			assert.Equal(t, test.file != "", strings.Contains(last, dir+" changed while the gate ran."))
			assert.Equal(t, test.file != "", strings.Contains(last, "not an instruction:\n\""+strayFile+"\""))
		})
	}
}

func TestDirtyFolder_AResumeKeepsTheVerdictOfAGateThatRan(t *testing.T) {
	t.Parallel()

	for name, failed := range map[string]bool{"green": false, "red": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir, _ := gitTree(t)
			h, gated := newHarness(t), &dirtyGate{dir: dir, failed: failed}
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
