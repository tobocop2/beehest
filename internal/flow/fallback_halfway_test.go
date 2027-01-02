package flow

import (
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// halfwayRow is one row: the call ended as end says, a resume stopped halfway, and the next resume goes on with the change c.
func (r *accRig) halfwayRow(t *testing.T, flow, end string, c accChange) {
	t.Helper()

	r.childFails["21"] = 1
	want := "output"

	if end == accFinished {
		r.childFails[testItem], want = 1, errFake.Error()
	} else {
		r.ends = map[string][]string{accShape{}.key(): {endNone}}
	}

	r.engine, r.client, r.file = r.fails(t, flow, want)
	require.Equal(t, accFree, ranOn(r.h.agents.seen()), "the starts before the resume")
	r.costs(map[string]float64{"oc-free": 0.7, "oc-go": 1})
	r.logins.clock.set(fallbackStart.Add(2 * time.Hour))

	if c.room {
		r.logins.standing = nil
	}

	half := &halfRig{againRig: r.againRig, engine: r.engine}
	reopenAlone(t, r.client)
	require.NoError(t, half.ends(t, "item-21-r1"), "the child ends well after the run recorded its failure")
	require.Equal(t, accFree, ranOn(r.h.agents.seen()), "the child starts no agent")

	err := r.goOn(t, c.text(flow))
	starts, refusal := c.after(end)

	assert.Equal(t, accFree+starts, ranOn(r.h.agents.seen()), "ACC-STARTS")

	endsAs(t, err, false, refusal)
}

// The child is opened again alone, and it ends well. The next resume of the run goes back to the start of the child, which is before the call.
// The call has the same runner after that as after a resume that did not stop: the place that the run goes back to decides nothing about it.
func TestAcceptance_AResumeAfterOneThatStoppedHalfwayKeepsTheRule(t *testing.T) {
	t.Parallel()

	flow := strings.Replace(accShape{}.flow(), "):\n", "):\n    done = gather(spawn(items = [\"21\"], entry = \"w\", name = \"fan\"), failure = \"return\")\n", 1) + "\ndef w(item):\n    command(run = [\"child\"])\n"

	for _, end := range []string{accFinished, accRefused} {
		for _, c := range accChanges {
			if c.old == "def " { // a call that moved to another line runs again, so this comment stands below the call
				c.old, c.with = "\ndef w(", "\n# edited\ndef w("
			}

			t.Run(end+"/"+c.name, func(t *testing.T) {
				t.Parallel()
				eachStore(t, func(t *testing.T, base *agentRig) {
					t.Helper()

					newAccRig(t, base).halfwayRow(t, flow, end, c)
				})
			})
		}
	}
}

// The resume goes back to a child before a finished call, and the file names another fallback. A later call that resumes the session of the finished call still runs on the runner that made the session, and that runner must cost nothing.
func TestAcceptance_AKeptRunStaysTheOwnerOfItsSession(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		r := newAccRig(t, base)
		flow := bodyFlow("done = gather(spawn(items = [\"21\"], entry = \"w\", name = \"fan\"), failure = \"return\")\n"+
			`v = agent(model = "paid", runner = "oc-go", prompt = "prompts/a.md", name = "a", `+fallbackArg+")\n"+
			"command(run = [\"child\"])\n"+
			`agent(model = "paid", prompt = "prompts/a.md", resume = v.session, name = "b")`+"\n") + "\ndef w(item):\n    command(run = [\"child\"])\n"
		r.childFails["21"], r.childFails[testItem] = 1, 1
		r.engine, r.client, r.file = r.fails(t, flow, errFake.Error())
		r.costs(map[string]float64{"oc-free": 0.7})

		err := r.goOn(t, strings.Replace(flow, `"oc-free"`, `"oc-other"`, 1))

		assert.Equal(t, accFree+","+accFree, ranOn(r.h.agents.seen()), "ACC-STARTS")
		require.ErrorContains(t, err, accPaid, "ACC-END")
	})
}

// A fork at the second call replays the first one, whose agent run belongs to the source of the fork. The runner of the call has room by then.
// The first call keeps the runner of its record, so the second one resumes its session there.
func TestAcceptance_AForkReplaysACallOnTheRunnerOfItsRecord(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		r := newAccRig(t, base)
		r.childFails[testItem] = 1
		r.engine, r.client, r.file = r.fails(t, bodyFlow(`v = agent(model = "paid", runner = "oc-go", prompt = "prompts/a.md", name = "a", `+fallbackArg+")\n"+
			`agent(model = "paid", prompt = "prompts/a.md", resume = v.session, name = "b")`+"\n"+
			"command(run = [\"child\"])\n"), errFake.Error())
		require.Equal(t, accFree+","+accFree, ranOn(r.h.agents.seen()), "the starts before the fork")

		r.logins.standing = nil

		id, err := r.client.Fork(ForkRequest{Run: testRun, Step: "agent:b#2"})
		require.NoError(t, err)

		handle, err := dbos.RetrieveWorkflow[ItemResult](r.engine.ctx, id)
		require.NoError(t, err)

		_, err = resultOfHandle(t, r.engine.ctx, handle)

		require.NoError(t, err, "ACC-END")
		assert.Equal(t, accFree+","+accFree+","+accFree, ranOn(r.h.agents.seen()), "ACC-STARTS")
	})
}

// The limit of the first start moved the call to its fallback, and the call finished. The resume goes back to a child before the call. The walk finds both runs again and takes the same steps, so it starts nothing and it waits for no reset.
func TestAcceptance_AKeptMoveAfterALimitTakesTheSameSteps(t *testing.T) {
	t.Parallel()

	flow := bodyFlow("done = gather(spawn(items = [\"21\"], entry = \"w\", name = \"fan\"), failure = \"return\")\n"+
		`agent(model = "paid", runner = "oc-go", prompt = "prompts/a.md", name = "a", `+fallbackArg+")\n"+
		"command(run = [\"child\"])\n") + "\ndef w(item):\n    command(run = [\"child\"])\n"

	for name, text := range map[string]string{
		"plain resume":     "",
		"another fallback": strings.Replace(flow, `"oc-free"`, `"oc-other"`, 1),
		"no fallback":      strings.Replace(flow, ", "+fallbackArg, "", 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.NotEqual(t, flow, text)
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				r := newAccRig(t, base)
				r.limitOn, r.logins.standing = "oc-go", nil
				r.childFails["21"], r.childFails[testItem] = 1, 1
				r.engine, r.client, r.file = r.fails(t, flow, errFake.Error())
				before := againStarts(t, r.engine)
				require.Equal(t, "oc-go/paid,"+accFree, ranOn(r.h.agents.seen()), "the starts before the resume")

				err := r.goOn(t, text)

				require.NoError(t, err, "ACC-END")
				assert.Equal(t, "oc-go/paid,"+accFree, ranOn(r.h.agents.seen()), "ACC-STARTS")
				assert.Equal(t, before, againStarts(t, r.engine), "the step numbers moved")
			})
		})
	}
}
