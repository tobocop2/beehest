package cli_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/gate"
)

func TestStatus_AGreenGateNamesEachStepItsCountsTheHostAndTheLog(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.infos = []flow.RunInfo{{
		ID: "a-r1", State: "done",
		RunProgress: flow.RunProgress{Gate: &flow.GateSeen{
			Passed: boolPtr(true), Head: "abc123", BuildHost: "cluster", Log: "/work/.beehest/7.log",
			Steps: []flow.StepSeen{{Name: "lint", Status: "pass"}, {Name: "unit", Status: "pass", Tests: &gate.TestCount{Ran: 12, Skipped: 1}}},
		}},
	}}

	code, stdout, stderr := rig.execute(t.Context(), "status")

	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "gate pass at abc123: lint pass, unit pass (12 ran, 1 skipped), host cluster, log /work/.beehest/7.log")
}

func TestStatus_TheLineOfAGreenGateCarriesTheCountsTheHostAndTheLog(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ log, want string }{
		"plain":      {log: "/work/.beehest/7.log", want: "log=/work/.beehest/7.log"},
		"with_space": {log: "/my work/7.log", want: `log="/my work/7.log"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newRig(t)
			rig.steering.view = flow.RunSteps{Run: "item-14-r1", State: "done", Steps: []flow.StepLine{{
				Name: "gate:g#1", State: "done", Started: time.Date(2026, 10, 31, 9, 0, 0, 0, time.UTC), Seconds: secs(3), Passed: boolPtr(true),
				BuildHost: "cluster", Log: test.log,
				Gate: []flow.GateStep{{Name: "lint", Status: "pass"}, {Name: "unit", Status: "pass", Tests: &gate.TestCount{Ran: 12, Skipped: 1}}},
			}}}

			code, stdout, stderr := rig.execute(t.Context(), "status", "item-14-r1")

			require.Equal(t, 0, code, stderr)
			assert.Equal(t, "gate:g#1\t2026-10-31T09:00:00Z\t3s\tdone\tgate=pass steps=lint:pass,unit:pass ran=unit:12 skipped=unit:1 host=cluster "+test.want+"\nrun\tdone\n", stdout)
		})
	}
}

func TestResume_UnderAServeSaysThatTheServeContinuesTheRun(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.serving = true

	code, stdout, stderr := rig.execute(t.Context(), "resume", "12")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "The run of item 12 is queued and beehest serve continues it. Run beehest run 12 p to wait for its result.\n", stdout)
}

func TestResume_SaysThatTheRunIsQueuedAndNamesTheNextCommand(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, stdout, stderr := rig.execute(t.Context(), "resume", "12")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "The run of item 12 is queued. Run beehest run 12 p to continue it.\n", stdout)

	code, _, stderr = rig.execute(t.Context(), "run", "12")
	assert.Equal(t, 0, code, "the command that the line names runs: %s", stderr)
}

func TestResume_ARefusedResumeSaysNothingAboutAQueue(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.err = errFake

	code, stdout, _ := rig.execute(t.Context(), "resume", "12")

	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
}

func TestAnswer_TheNoteGoesWithTheAnswer(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, _, stderr := rig.execute(t.Context(), "answer", "12", "2", "--note", "only after the release")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, []string{"answer 12 2 note=only after the release"}, rig.steering.calls)
}

func TestAnswer_PrintsTheChoiceThatItSent(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.choice = "Drop after a day"

	code, stdout, stderr := rig.execute(t.Context(), "answer", "12", "2")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "12\tanswered\tDrop after a day\n", stdout)
}

func TestAnswer_AllPrintsTheChoiceThatEachRunGot(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.infos = []flow.RunInfo{waiting("12", "p", "which?")}
	rig.steering.choice = "keep"

	code, stdout, stderr := rig.execute(t.Context(), "answer", "--all", "1")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "12\tanswered\tkeep\n", stdout)
}
