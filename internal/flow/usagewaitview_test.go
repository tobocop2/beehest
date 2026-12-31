package flow

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestUsageWait_TheStatusSaysWhatTheRunWaitsForInPlaceOfTheStepName(t *testing.T) {
	t.Parallel()

	own, fallback := sevenDayWait("one", 93), sevenDayWait("free", 99)
	fallback.ResetsAt = waitReset.Add(-time.Minute * 30)

	for name, tc := range map[string]struct {
		flow string
		line string
		want model.UsageWait
	}{
		"the_pick_of_the_run": {defaultFlow, usageWaitLine, own},
		// The fallback gets room first, so the wait depends on it and the text names it.
		"a_call_with_a_fallback": {fallbackCall, "agent:c0#1", fallback},
	} {
		onBothDatabases(t, name, func(t *testing.T, h *harness) {
			t.Helper()

			h.flowIs(t, tc.flow)
			h.wall = func() time.Time { return waitReset.Add(-time.Hour) }
			h.picker = &waitingPool{refusals: -1, waits: []model.UsageWait{own}, standing: Standing{State: StandingSpent, Reset: fallback.ResetsAt, Wait: fallback}}
			out := &safeBuffer{}
			engine := loggedEngine(t, h, out)
			client := h.client(t, testVersion)
			done := runInBackground(engine, testItem)
			read := newStatusRead(client)

			waitOn(t, waiting[struct{}]{what: "the status to show the wait for the limit", run: runOfClient(t, client), last: read.last, read: func() (struct{}, bool, error) {
				infos := read.next()

				return struct{}{}, read.err == nil && len(infos) == 1 && infos[0].UsageWait != nil, nil
			}})

			info := onlyRun(t, client)
			require.NotNil(t, info.UsageWait)
			assert.Equal(t, tc.want, *info.UsageWait)
			assert.Empty(t, info.Now, "the text names no step of the engine")
			assert.Contains(t, info.Notes(), "waits for a usage limit: "+tc.want.Text())

			text, err := json.Marshal(info)
			require.NoError(t, err)
			assert.Contains(t, string(text), `"usage_wait":{"login":"`+tc.want.Login+`","window":"seven_day"`)
			assert.NotContains(t, string(text), sleepStep)

			view, err := client.Steps(info.ID)
			require.NoError(t, err)
			require.NotEmpty(t, view.Steps)

			last := view.Steps[len(view.Steps)-1]
			assert.Equal(t, tc.line, last.Name)
			assert.Equal(t, &tc.want, last.UsageWait)
			assert.Equal(t, &tc.want, view.UsageWait)

			require.Len(t, waitLines(out), 1)
			assert.Contains(t, waitLines(out)[0], "login="+tc.want.Login)

			require.NoError(t, client.Cancel(testItem))
			h.tick(t)
			require.ErrorIs(t, receive(t, done).err, dbos.ErrWorkflowCancelled)
			assert.Nil(t, onlyRun(t, client).UsageWait, "a run that ended waits for nothing")

			ended, err := client.Steps(info.ID)
			require.NoError(t, err)
			assert.Nil(t, ended.UsageWait)

			for _, step := range ended.Steps {
				assert.Nil(t, step.UsageWait, step.Name)
			}
		})
	}
}

func TestUsageWaitOf_ReadsTheChoiceBeforeTheSleepThatIsLast(t *testing.T) {
	t.Parallel()

	wait := sevenDayWait("one", 93)
	choice, err := json.Marshal(loginChoice{Wait: &wait})
	require.NoError(t, err)

	record := func(name string) dbos.StepInfo { return dbos.StepInfo{StepName: name, Output: string(choice)} }
	sleep := dbos.StepInfo{StepName: sleepStep}

	for name, tc := range map[string]struct {
		records []dbos.StepInfo
		want    *model.UsageWait
	}{
		"a_pick_then_the_sleep":            {[]dbos.StepInfo{record("login#1"), sleep}, &wait},
		"a_recorded_wait_then_the_sleep":   {[]dbos.StepInfo{record("c0/usage-wait"), sleep}, &wait},
		"the_sleep_ended_and_a_step_began": {[]dbos.StepInfo{record("login#1"), sleep, record("login#2")}, nil},
		"a_sleep_after_another_step":       {[]dbos.StepInfo{record("command#1"), sleep}, nil},
		"a_pick_with_no_sleep":             {[]dbos.StepInfo{record("login#1")}, nil},
		"a_pick_then_another_step":         {[]dbos.StepInfo{record("login#1"), {StepName: "command#1"}}, nil},
		"only_a_sleep":                     {[]dbos.StepInfo{sleep}, nil},
		"no_record":                        {nil, nil},
		"a_pick_that_found_a_login":        {[]dbos.StepInfo{{StepName: "login#1", Output: `{"login":"alice"}`}, sleep}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, usageWaitOf(tc.records))
		})
	}
}
