package flow

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// The acceptance table of a call with a free fallback that a resume goes on with. The call names the runner oc-go and the fallback oc-free.
// No case depends on time: the ends of the starts, the kill and the usage of the runners are set by the test, one after the other.

const (
	accOwn   = "oc-go/paid"
	accFree  = "oc-free/free-model"
	accOther = "oc-other/free-model"
	accThird = "oc-third/free-model"

	accFinished    = "finished, the next step failed"
	accRefused     = "refused output"
	accLimited     = "moved by a limit, refused output"
	accKilled      = "killed"
	accLimitKilled = "moved by a limit, killed"

	accPaid = "declared free"
)

// accShape is where the call is and how it is written.
type accShape struct {
	name           string
	child, unnamed bool
	readOnly       bool
	// lines puts the two calls of a test with two calls on two lines, not in a loop. oneName gives both the same name.
	lines, oneName bool
}

var accShapes = []accShape{
	{name: "run, name, edits"},
	{name: "run, no name, edits", unnamed: true},
	{name: "run, name, no edits", readOnly: true},
	{name: "child, name, edits", child: true},
	{name: "child, no name, no edits", child: true, unnamed: true, readOnly: true},
}

// item is the item whose run holds the call.
func (s accShape) item() string {
	if s.child {
		return "21"
	}

	return testItem
}

// key names the call in the ends of the rig.
func (s accShape) key() string {
	if s.unnamed {
		return s.item() + " agent"
	}

	return s.item() + " a"
}

// flow is the workflow file: the call, then a command that fails as often as the rig says.
func (s accShape) flow() string {
	call := `v = agent(model = "paid", runner = "oc-go", prompt = "prompts/a.md", outputs = ["verdict"], output_tries = 1`
	if !s.unnamed {
		call += `, name = "a"`
	}

	if s.readOnly {
		call += ", edits = False"
	}

	body := call + ", " + fallbackArg + ")\n" + `command(run = ["child"])` + "\n"
	if !s.child {
		return bodyFlow(body)
	}

	return strings.Replace(bodyFlow(body), "def main(", "def w(", 1) + "\n" +
		bodyFlow("done = gather(spawn(items = [\"21\"], entry = \"w\", name = \"fan\"), failure = \"return\")\nif not done.results[0].ok:\n    fail(\""+againFails+"\")\n")
}

// accRig is a rig whose starts cost what the test says, and whose first start on limitOn a rate limit stops.
type accRig struct {
	*againRig

	logins  *spentPool
	costMu  sync.Mutex
	dollars map[string]float64
	limitOn string
	// roomAfter is the number of the start after which every runner has room. 0 is never.
	roomAfter, started int

	engine *Engine
	client *Client
	file   string
}

var accSpent = map[string]Standing{"oc-go": {State: StandingSpent, Reset: fallbackStart.Add(24 * time.Hour)}}

func newAccRig(t *testing.T, base *agentRig) *accRig {
	t.Helper()

	rig, logins := joinRig(t, base)
	rig.childFails = map[string]int{}
	r := &accRig{againRig: rig, logins: logins, dollars: map[string]float64{}}
	logins.standing = accSpent
	rig.h.agents.result = func(q AgentRequest) agent.Result {
		r.costMu.Lock()
		limited := r.limitOn == q.Login
		if limited {
			r.limitOn = ""
		}

		cost := r.dollars[q.Login]
		r.started++
		if r.started == r.roomAfter {
			logins.room.Store(true)
		}
		r.costMu.Unlock()

		if limited {
			return agent.Result{Outcome: agent.OutcomeLimited, Session: "s-limit", Limit: &agent.Limit{Kind: agent.LimitRate, Window: "five_hour", ResetsAt: fallbackStart.Add(time.Hour)}}
		}

		out := rig.answer(q)
		out.Cost = cost

		return out
	}

	return r
}

// costs sets what each later start reports. A start on the first fallback then costs money, and so does one on the runner of the call.
func (r *accRig) costs(dollars map[string]float64) {
	r.costMu.Lock()
	defer r.costMu.Unlock()

	r.dollars = dollars
}

// first runs the flow until the call ended as end says.
func (r *accRig) first(t *testing.T, s accShape, end string) {
	t.Helper()

	want := "output"

	switch end {
	case accFinished:
		r.childFails[s.item()], want = 1, errFake.Error()
	case accRefused:
		r.ends = map[string][]string{s.key(): {endNone}}
	case accLimited:
		r.ends = map[string][]string{s.key(): {endNone}}
		r.limitOn, r.logins.standing = "oc-go", nil
	case accKilled:
		r.h.agents.hangAt = 1
	case accLimitKilled:
		r.h.agents.hangAt = 2
		r.limitOn, r.logins.standing = "oc-go", nil
	}

	if r.h.agents.hangAt > 0 {
		r.kill(t, s.flow())

		return
	}

	if s.child {
		want = againFails
	}

	r.engine, r.client, r.file = r.fails(t, s.flow(), want)
}

// kill stops the engine while the agent at hangAt runs, and ends the lease of its run.
func (r *accRig) kill(t *testing.T, flow string) {
	t.Helper()

	r.file = flowFile(t, flow, againPrompt)
	stopCtx, stop := context.WithCancel(t.Context())
	defer stop()

	first, err := NewEngine(stopCtx, r.h.opts, r.h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	in, err := pinnedInput(first.checker, testItem, testProject, r.file, modeOff())
	require.NoError(t, err)

	hang := r.h.agents.hangAt

	go func() { _, _ = first.run(in) }() //nolint:errcheck // the stop of the engine ends the run, and the test reads the store

	waitOn(t, conditionOf(runOfEngine(t, first), func() bool { return len(r.h.agents.seen()) == hang && r.h.agents.running() == 1 }))
	stop()
	require.NoError(t, first.Shutdown(context.WithoutCancel(t.Context())))
	expireLease(r.h)

	r.h.agents.hangAt = 0
	r.client = r.h.client(t, testVersion)
}

// goOn resumes the run and returns its end. An empty text is a resume with no change: a killed run goes on when an engine starts. Any other text is the file of a resume --on-this-file.
func (r *accRig) goOn(t *testing.T, text string) error {
	t.Helper()

	switch {
	case text != "":
		require.NoError(t, os.WriteFile(r.file, []byte(text), 0o600))
		require.NoError(t, r.client.ResumeOnThisFile(testItem))
	case r.engine != nil:
		_, err := resumeAndJoin(t, r.engine, r.client)

		return err
	}

	if r.engine == nil {
		r.engine = r.h.engine(t)
	}

	handle, err := dbos.RetrieveWorkflow[ItemResult](r.engine.ctx, testRun)
	require.NoError(t, err)

	_, err = resultOfHandle(t, r.engine.ctx, handle)

	return err
}

// runsRow reports whether a table with this number of shapes runs the row. The flag again-all runs every row. The suite runs each change after each end in one shape, and at is the sum of the three indexes.
func runsRow(at, shapes int) bool { return *againAll || at%shapes == 0 }

// accChange is an edit of the file between the first end and the resume. room gives the runner of the call room again.
type accChange struct {
	name      string
	old, with string
	room      bool
}

var accChanges = []accChange{
	{name: "plain resume"},
	{name: "plain resume, own runner has room", room: true},
	{name: "a comment", old: "def ", with: "# edited\ndef "},
	{name: "a comment, own runner has room", old: "def ", with: "# edited\ndef ", room: true},
	{name: "another fallback", old: `"oc-free"`, with: `"oc-other"`},
	{name: "another fallback, own runner has room", old: `"oc-free"`, with: `"oc-other"`, room: true},
	{name: "no fallback", old: ", " + fallbackArg, with: ""},
	{name: "another runner", old: `runner = "oc-go"`, with: `runner = "oc-new"`},
}

// text is the edited file, or an empty text for a resume with no change.
func (c accChange) text(flow string) string {
	if c.old == "" {
		return ""
	}

	return strings.Replace(flow, c.old, c.with, 1)
}

// after lists the start that the resume makes, and the error that the run ends with. A finished call starts nothing.
// An open call goes on with the runner of its last start while the file names it, and a cost there is refused. Else it runs on its own runner when that has room, or when it is the only one, and on the fallback of the file when not.
func (c accChange) after(end string) (starts, refusal string) {
	switch {
	case end == accFinished:
		return "", ""
	case strings.HasPrefix(c.name, "no fallback"), strings.HasPrefix(c.name, "another fallback") && c.room:
		return "," + accOwn, ""
	case strings.HasPrefix(c.name, "another fallback"):
		return "," + accOther, ""
	}

	return "," + accFree, accPaid
}

// endsAs checks the end of a run that a resume went on with. An empty refusal is a good end. A parent names only the failure of its child.
func endsAs(t *testing.T, err error, child bool, refusal string) {
	t.Helper()

	switch {
	case refusal == "":
		require.NoError(t, err, "ACC-END")
	case child:
		require.ErrorContains(t, err, againFails, "ACC-END")
	default:
		require.ErrorContains(t, err, refusal, "ACC-END")
	}
}

// row is one row of the table: the call ended as end says, and the resume goes on with the change c.
func (r *accRig) row(t *testing.T, s accShape, end string, c accChange) {
	t.Helper()

	r.first(t, s, end)

	want := accFree
	if end == accLimited || end == accLimitKilled {
		want = accOwn + "," + accFree
	}

	require.Equal(t, want, ranOn(r.h.agents.seen()), "the starts before the resume")
	r.costs(map[string]float64{"oc-free": 0.7, "oc-go": 1})
	r.logins.clock.set(fallbackStart.Add(2 * time.Hour))

	r.logins.standing = accSpent
	if c.room {
		r.logins.standing = nil
	}

	err := r.goOn(t, c.text(s.flow()))
	starts, refusal := c.after(end)

	assert.Equal(t, want+starts, ranOn(r.h.agents.seen()), "ACC-STARTS")

	endsAs(t, err, s.child, refusal)
}

func TestAcceptance_AResumeRunsAnOpenCallOnARunnerOfTheFileAndAFinishedCallNever(t *testing.T) {
	t.Parallel()

	for i, s := range accShapes {
		for j, end := range []string{accFinished, accRefused, accLimited, accKilled, accLimitKilled} {
			for k, c := range accChanges {
				if !runsRow(i+j+k, len(accShapes)) {
					continue
				}

				t.Run(s.name+"/"+end+"/"+c.name, func(t *testing.T) {
					t.Parallel()
					eachStore(t, func(t *testing.T, base *agentRig) {
						t.Helper()

						newAccRig(t, base).row(t, s, end, c)
					})
				})
			}
		}
	}
}

// resumeEach resumes the run once for each fallback runner in files and returns the last end. An empty runner is a resume with no change. starts lists the start before the first resume, and then one for each resume.
func (r *accRig) resumeEach(t *testing.T, s accShape, files, starts []string) error {
	t.Helper()

	var err error

	for i, runner := range files {
		text := ""
		if runner != "" {
			text = strings.Replace(s.flow(), `"oc-free"`, `"`+runner+`"`, 1)
		}

		err = r.goOn(t, text)
		assert.Equal(t, strings.Join(starts[:i+2], ","), ranOn(r.h.agents.seen()), "ACC-STARTS after resume %d", i+1)
	}

	return err
}

// Each resume gives the call one new try, on the runner that the file of that resume names. The last file names the first fallback again.
func TestAcceptance_ASecondAndAThirdResumeFollowTheFileOfEach(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ files, starts []string }{
		"a new file at each resume":        {[]string{"oc-other", "oc-third", "oc-free"}, []string{accFree, accOther, accThird, accFree}},
		"a plain resume between two files": {[]string{"oc-other", "", "oc-third"}, []string{accFree, accOther, accOther, accThird}},
	} {
		for _, s := range accShapes {
			t.Run(s.name+"/"+name, func(t *testing.T) {
				t.Parallel()
				eachStore(t, func(t *testing.T, base *agentRig) {
					t.Helper()

					r := newAccRig(t, base)
					r.ends = map[string][]string{s.key(): {endNone, endNone, endNone}}

					want := "output"
					if s.child {
						want = againFails
					}

					r.engine, r.client, r.file = r.fails(t, s.flow(), want)

					require.NoError(t, r.resumeEach(t, s, c.files, c.starts), "ACC-END")
				})
			})
		}
	}
}

// A run on the free fallback reported a cost. The refusal is the end of the run: no resume starts the call again, whatever the file says.
func TestAcceptance_ARefusedCostStaysRefusedAndStartsNothing(t *testing.T) {
	t.Parallel()

	for _, s := range accShapes {
		for _, c := range accChanges {
			t.Run(s.name+"/"+c.name, func(t *testing.T) {
				t.Parallel()
				eachStore(t, func(t *testing.T, base *agentRig) {
					t.Helper()

					r := newAccRig(t, base)
					r.costs(map[string]float64{"oc-free": 0.7})

					want := accPaid
					if s.child {
						want = againFails
					}

					r.engine, r.client, r.file = r.fails(t, s.flow(), want)

					if c.room {
						r.logins.standing = nil
					}

					err := r.goOn(t, c.text(s.flow()))

					assert.Equal(t, accFree, ranOn(r.h.agents.seen()), "ACC-STARTS")
					require.ErrorContains(t, err, want, "ACC-END")
				})
			})
		}
	}
}

// The run recorded the prompt and the start commit of the call before its first start. The start on another fallback gets both from there, whatever the prompt file and the folder hold now.
func TestAcceptance_AStartOnAnotherFallbackKeepsThePromptAndTheStartCommit(t *testing.T) {
	t.Parallel()

	for _, s := range accShapes[:3] {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				r := newAccRig(t, base)
				r.first(t, s, accRefused)
				require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(r.file), "prompts", "a.md"), []byte("Edited. "+againPrompt), 0o600))
				gitIn(t, r.dir, "commit", "-q", "--allow-empty", "-m", "a commit after the first start")

				require.NoError(t, r.goOn(t, strings.Replace(s.flow(), `"oc-free"`, `"oc-other"`, 1)))
				require.Equal(t, accFree+","+accOther, ranOn(r.h.agents.seen()))

				starts, err := startedPhases(r.client.store(), dbos.WithFilterParentWorkflowID(testRun))
				require.NoError(t, err)
				require.Len(t, starts, 2)
				assert.NotContains(t, starts[1].Prompt, "Edited")

				added, kept := strings.CutPrefix(starts[1].Prompt, starts[0].Prompt)
				assert.True(t, kept, "the prompt of the call comes first")
				assert.Contains(t, added, "beehest refused the output file of this step:")
				assert.NotEmpty(t, starts[0].StartHead)
				assert.Equal(t, starts[0].StartHead, starts[1].StartHead)
			})
		})
	}
}
