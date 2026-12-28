package ssh_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/sshtest"
	"github.com/tobocop2/beehest/internal/model"
)

// waitWhileHeld waits for a job whose marker says what it waits for, on a machine whose load read prints the lines of the holders. The stop limit is 5 minutes.
func waitWhileHeld(t *testing.T, waitsFor, holders string, plan func(m *sshtest.Machine)) (*sshtest.Machine, model.JobState, error) {
	t.Helper()

	m := sshtest.New(hosttest.Working)
	cfg := configRoot(sshtest.Root + "/work")
	cfg.StopLimit = 5 * time.Minute
	h, _, _ := newHost(t, m, cfg)

	id, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: hosttest.PassingCommand, Slot: model.Slot{Class: "gate", Count: 2}})
	require.NoError(t, err)

	marker := sshtest.Root + "/work/.beehest/" + string(id) + ".waiting"

	m.Mu.Lock()
	m.Units[string(id)].Live = 4
	m.Files[marker], m.Texts[marker] = true, waitsFor
	m.Say = map[string]string{"timeout ": loadHead + holders + "beehest-df\n" + hosttest.DF}

	if plan != nil {
		plan(m)
	}
	m.Mu.Unlock()

	state, err := h.Wait(t.Context(), id)

	return m, state, err
}

func TestHeldPlace_AJobThatOnlyCanceledJobsKeepOutEndsWithTheNameOfOne(t *testing.T) {
	t.Parallel()

	for name, c := range map[string][2]string{
		"every_slot_of_the_class":     {"slot gate 2", "beehest-held gate 1 41 beehest-old.service 301\nbeehest-held gate 2 42 beehest-b.service 900\n"},
		"a_slot_beside_a_higher_lock": {"slot gate 1", "beehest-held gate 1 41 beehest-old.service 301\nbeehest-held gate 2 42 beehest-b.service\n"},
		"the_whole_host":              {"whole", "beehest-whole held beehest-old 300\n"},
		"a_job_before_a_whole_host":   {"jobs", "beehest-held bench 1 41 beehest-live.service\nbeehest-held gate 1 42 beehest-old.service 300\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m, _, err := waitWhileHeld(t, c[0], c[1], nil)

			require.ErrorIs(t, err, host.ErrPlaceHeld)
			require.ErrorContains(t, err, "job beehest-old was canceled")
			require.ErrorContains(t, err, "`systemctl --user stop beehest-old`")
			assert.True(t, m.Units["beehest-n1"].Stopped, "the job that waits is stopped, so it never starts later with no one that waits for it")
		})
	}
}

func TestHeldPlace_AJobThatALiveJobOrADrainKeepsOutGoesOnWaiting(t *testing.T) {
	t.Parallel()

	for name, c := range map[string][2]string{
		"one_slot_has_a_live_job":            {"slot gate 2", "beehest-held gate 1 41 beehest-old.service 900\nbeehest-held gate 2 42 beehest-b.service\n"},
		"the_cancel_is_under_the_stop_limit": {"slot gate 1", "beehest-held gate 1 41 beehest-old.service 299\n"},
		"another_class":                      {"slot gate 1", "beehest-held bench 1 41 beehest-old.service 900\n"},
		"a_free_slot":                        {"slot gate 2", "beehest-held gate 1 41 beehest-old.service 900\n"},
		"a_live_whole_host_job":              {"whole", "beehest-whole held beehest-live\n"},
		"live_jobs_before_a_whole_host":      {"jobs", "beehest-held bench 1 41 beehest-live.service\n"},
		"a_drain":                            {"drain", "beehest-held gate 1 41 beehest-old.service 900\n"},
		"a_marker_with_no_text":              {"", "beehest-held gate 1 41 beehest-old.service 900\n"},
		"a_marker_with_no_count":             {"slot gate", "beehest-held gate 1 41 beehest-old.service 900\n"},
		"a_marker_with_a_bad_count":          {"slot gate x", "beehest-held gate 1 41 beehest-old.service 900\n"},
		"a_load_text_that_is_not_read":       {"slot gate 1", "beehest-held gate\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, state, err := waitWhileHeld(t, c[0], c[1], nil)

			require.NoError(t, err)
			assert.Equal(t, model.JobSucceeded, state)
		})
	}
}

func TestHeldPlace_AWaitingJobThatCannotBeStoppedIsAnError(t *testing.T) {
	t.Parallel()

	for _, call := range []string{"systemctl --user stop", "touch"} {
		_, _, err := waitWhileHeld(t, "slot gate 1", "beehest-held gate 1 41 beehest-old.service 900\n",
			func(m *sshtest.Machine) { m.Fail = map[string]int{call: 1} })

		require.Error(t, err, call)
		require.NotErrorIs(t, err, host.ErrPlaceHeld, call)
	}
}

func TestHeldPlace_TheMarkerOfAWaitingJobSaysWhatItWaitsFor(t *testing.T) {
	t.Parallel()

	requireFlock(t)

	gate := model.Slot{Class: "gate", Count: 1}

	for name, c := range map[string]struct {
		holder, waiter model.Slot
		drain          bool
		want           string
	}{
		"a_slot":                 {gate, gate, false, "slot gate 1\n"},
		"the_running_jobs":       {gate, whole("bench"), false, "jobs\n"},
		"the_whole_host_job":     {whole("bench"), gate, false, "whole\n"},
		"another_whole_host_job": {whole("bench"), whole("bench"), false, "whole\n"},
		"the_drain":              {gate, gate, true, "drain\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			holder := newEngine(t, root, "a").submitSlot(c.holder)
			eventually(t, "the holder starts", holder.started)

			if c.drain {
				require.NoError(t, os.WriteFile(filepath.Join(root, ".beehest", host.DrainMarker), nil, 0o600))
			}

			waiter := newEngine(t, root, "b").submitSlot(c.waiter)

			eventually(t, "the marker says what the job waits for", func() bool {
				text, err := os.ReadFile(waiter.waitingFile())

				return err == nil && string(text) == c.want
			})
			assert.False(t, waiter.started())
		})
	}
}

func TestCancel_AStopThatFailsNamesTheCommandThatStopsTheJob(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	h, _, _ := newHost(t, m, configRoot(sshtest.Root+"/work"))
	id, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: hosttest.PassingCommand})
	require.NoError(t, err)

	m.Mu.Lock()
	m.Drops = -1
	m.Mu.Unlock()

	err = h.Cancel(t.Context(), id)

	require.ErrorContains(t, err, "may still run")
	require.ErrorContains(t, err, "systemctl --user stop "+string(id))
}

func TestReadLoad_AHolderSaysHowLongAgoItWasCanceled(t *testing.T) {
	t.Parallel()

	load, err := readAnswer(t, loadHead+"beehest-held gate 1 41 beehest-a.service 7\nbeehest-held gate 2 42 beehest-b.service\nbeehest-whole held beehest-a 7\nbeehest-df\n"+hosttest.DF)

	require.NoError(t, err)
	assert.Equal(t, []time.Duration{7 * time.Second, 0}, []time.Duration{load.Held[0].CanceledFor, load.Held[1].CanceledFor})
	assert.Equal(t, 7*time.Second, load.Whole.CanceledFor)

	for _, bad := range []string{"beehest-held gate 1 41 beehest-a.service -7\n", "beehest-whole held beehest-a x\n", "beehest-whole held beehest-a 7 8\n"} {
		_, err := readAnswer(t, loadHead+bad+"beehest-df\n"+hosttest.DF)
		require.Error(t, err, bad)
	}
}
