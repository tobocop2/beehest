package flow

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setStatus writes the status of the run id to the store.
func setStatus(t *testing.T, h *storeCase, id string, status dbos.WorkflowStatusType) {
	t.Helper()

	h.exec(t, "UPDATE %sworkflow_status SET status = '"+string(status)+"' WHERE workflow_uuid = '"+id+"'")
}

// attemptOnly runs the round item once with no later pass. The agents fail the run when fails is set.
func attemptOnly(t *testing.T, h *storeCase, fails bool) *Engine {
	t.Helper()

	h.flowIs(t, defaultFlow)
	engine := h.engine(t)

	if fails {
		h.agents.err = errFake
	}

	_, err := engine.Run(testRound, testProject)
	require.Equal(t, fails, err != nil, "the first run: %v", err)

	h.agents.err = nil

	return engine
}

// A resume reopens a canceled, failed or given-up attempt, and refuses each one that a later pass replaced. It reopens no open attempt.
func TestResume_AnAttemptOfARoundByItsStateAndALaterPass(t *testing.T) {
	t.Parallel()

	// An open attempt reads the same to a resume whether it runs or waits for an answer.
	for name, row := range map[string]struct {
		status dbos.WorkflowStatusType
		reopen bool
	}{
		"failed":            {status: dbos.WorkflowStatusError, reopen: true},
		"canceled":          {status: dbos.WorkflowStatusCancelled, reopen: true},
		"given_up":          {status: dbos.WorkflowStatusMaxRecoveryAttemptsExceeded, reopen: true},
		"running_or_paused": {status: dbos.WorkflowStatusPending},
	} {
		for _, replaced := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/later_pass_%t", name, replaced), func(t *testing.T) {
				t.Parallel()

				onNoticeStores(t, func(t *testing.T, h *storeCase) {
					t.Helper()

					failed := row.status != dbos.WorkflowStatusCancelled && row.status != dbos.WorkflowStatusPending

					pass := ""
					if replaced {
						pass = roundWithPass(t, h, failed)
					} else {
						attemptOnly(t, h, failed)
					}

					setStatus(t, h, testRoundRun, row.status)
					h.beside(t)

					err := h.client(t, testVersion).Resume(testRound)

					switch {
					case !row.reopen:
						require.ErrorIs(t, err, ErrWrongState)
						assert.Equal(t, row.status, h.status(t, testRoundRun))
					case replaced:
						require.ErrorIs(t, err, ErrWrongState)
						require.ErrorContains(t, err, "pass "+pass+" came after "+testRoundRun)
						require.ErrorContains(t, err, "beehest run "+testRound+" "+testProject)
						assert.Equal(t, row.status, h.status(t, testRoundRun))
					default:
						require.NoError(t, err)
						assert.NotEqual(t, row.status, h.status(t, testRoundRun))
					}
				})
			})
		}
	}
}

// Whatever the later pass did, the refusal names commands that work.
func TestResume_TheCommandsOfTheRefusalOfAReplacedAttemptWork(t *testing.T) {
	t.Parallel()

	for name, status := range map[string]dbos.WorkflowStatusType{
		"done":     dbos.WorkflowStatusSuccess,
		"failed":   dbos.WorkflowStatusError,
		"canceled": dbos.WorkflowStatusCancelled,
	} {
		for _, failed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s_pass/failed_attempt_%t", name, failed), func(t *testing.T) {
				t.Parallel()

				onNoticeStores(t, func(t *testing.T, h *storeCase) {
					t.Helper()

					pass := roundWithPass(t, h, failed)
					setStatus(t, h, pass, status)

					if !failed {
						setStatus(t, h, testRoundRun, dbos.WorkflowStatusCancelled)
					}

					h.beside(t)
					client := h.client(t, testVersion)

					err := client.Resume(testRound)
					require.ErrorContains(t, err, "pass "+pass+" came after "+testRoundRun)

					start := func() error {
						return client.CheckStart(t.Context(), testRound, testProject, writeFlow(t, defaultFlow), modeOff())
					}

					if failed {
						refused := start()
						require.ErrorIs(t, refused, errRunFailed, "a start needs the failed attempt ended")
						require.ErrorContains(t, refused, "Pass "+pass+" came after it")
						require.ErrorContains(t, refused, "beehest cancel "+testRound+". Run beehest run "+testRound+" "+testProject+" to start again")
						assert.NotContains(t, refused.Error(), "beehest resume")
						require.ErrorContains(t, err, "beehest cancel "+testRound+". ")
						require.NoError(t, client.Cancel(testRound))
					} else {
						assert.NotContains(t, err.Error(), "beehest cancel")
					}

					require.ErrorContains(t, err, "Run beehest run "+testRound+" "+testProject+" to start again")
					require.NoError(t, start())
				})
			})
		}
	}
}

// An open pass holds the item, so the advice is to wait for it.
func TestResume_AnAttemptBeforeAnOpenPassNamesTheRunThatWaitsForIt(t *testing.T) {
	t.Parallel()

	for name, failed := range map[string]bool{"canceled_attempt": false, "failed_attempt": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			onNoticeStores(t, func(t *testing.T, h *storeCase) {
				t.Helper()

				pass := roundWithPass(t, h, failed)
				setStatus(t, h, pass, dbos.WorkflowStatusPending)

				if !failed {
					setStatus(t, h, testRoundRun, dbos.WorkflowStatusCancelled)
				}

				h.beside(t)

				err := h.client(t, testVersion).Resume(testRound)

				require.ErrorContains(t, err, "pass "+pass+" came after "+testRoundRun)
				require.ErrorContains(t, err, "Run beehest run "+testRound+" "+testProject+" to wait for the pass")
				assert.Equal(t, failed, strings.Contains(err.Error(), "End the failed run first: beehest cancel "+testRound+". "))
				assert.Equal(t, dbos.WorkflowStatusPending, h.status(t, pass))
			})
		})
	}
}

// An open pass of another build does not move to this one: the commands of the refusal restart the round.
func TestResume_TheCommandsForAnOpenPassOfAnotherBuildRestartTheRound(t *testing.T) {
	t.Parallel()

	for name, failed := range map[string]bool{"canceled_attempt": false, "failed_attempt": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			onNoticeStores(t, func(t *testing.T, h *storeCase) {
				t.Helper()

				pass := roundWithPass(t, h, failed)
				setStatus(t, h, pass, dbos.WorkflowStatusPending)
				h.exec(t, "UPDATE %sworkflow_status SET application_version = 'another' WHERE workflow_uuid = '"+pass+"'")

				if !failed {
					setStatus(t, h, testRoundRun, dbos.WorkflowStatusCancelled)
				}

				h.beside(t)
				client := h.client(t, testVersion)

				err := client.Resume(testRound)

				require.ErrorContains(t, err, "pass "+pass+" came after "+testRoundRun)
				require.ErrorContains(t, err, "Run "+roundRestart(testRound)+" to end the pass, then run beehest run "+testRound+" "+testProject+" to start again on this build")

				if failed {
					require.ErrorContains(t, err, "beehest cancel "+testRound+". ")
					require.NoError(t, client.Cancel(testRound))
				}

				require.NoError(t, client.RestartRound(t.Context(), testRoundBase))
				require.NoError(t, client.CheckStart(t.Context(), testRound, testProject, writeFlow(t, defaultFlow), modeOff()))
			})
		})
	}
}

// A spawn of the round item refuses the failed attempt in the same words as a start.
func TestResume_ASpawnAfterAReplacedFailedAttemptNamesThePass(t *testing.T) {
	t.Parallel()

	onNoticeStores(t, func(t *testing.T, h *storeCase) {
		t.Helper()

		engine := attemptOnly(t, h, true)
		in, err := pinnedInput(moduleChecker(t), testRound, testProject, writeFlow(t, "def main(item):\n    pass\n"), modeOff())
		require.NoError(t, err)
		require.NoError(t, engine.runPass(in, 1))

		_, err = engine.planOne(engine.ctx, ItemInput{Item: testRound, Project: testProject}, testRound, nil, false)

		require.ErrorIs(t, err, errRunFailed)
		require.ErrorContains(t, err, errFake.Error())
		require.ErrorContains(t, err, "Pass "+passID(testRoundBase, 1, 1)+" came after it")
		assert.NotContains(t, err.Error(), "beehest resume")
		assert.Equal(t, errFake, engine.asClient().replacedFailure(errFake, run{}, testRound), "only the refusal after a failed run changes")
	})
}

// With no later pass, the refusal of a start still names the resume of the failed attempt, and no other refusal changes.
func TestResume_ARefusedStartWithNoLaterPassStillNamesResume(t *testing.T) {
	t.Parallel()

	onNoticeStores(t, func(t *testing.T, h *storeCase) {
		t.Helper()

		engine := attemptOnly(t, h, true)

		_, err := engine.planOne(engine.ctx, ItemInput{Item: testRound, Project: testProject}, testRound, nil, false)

		require.ErrorIs(t, err, errRunFailed)
		require.ErrorContains(t, err, "Run beehest resume "+testRound+" to continue it")
	})
}

// A resume on the file of the start is a plain resume, so it refuses the replaced attempt too.
func TestResume_OnTheUnchangedFileRefusesAReplacedAttempt(t *testing.T) {
	t.Parallel()

	onNoticeStores(t, func(t *testing.T, h *storeCase) {
		t.Helper()

		pass := roundWithPass(t, h, true)
		setStatus(t, h, pass, dbos.WorkflowStatusCancelled)
		h.beside(t)

		_, err := h.client(t, testVersion).ResumeRun(testRound, false, true)

		require.ErrorContains(t, err, "came after")
		assert.Equal(t, dbos.WorkflowStatusError, h.status(t, testRoundRun))
	})
}

// A resume that cannot read the run of the round is an error: it opens no attempt on a guess.
func TestResume_ARoundWhoseRunCannotBeReadIsAnError(t *testing.T) {
	t.Parallel()

	_, engine, _ := sleepingEngine(t)

	var failing atomic.Bool

	failing.Store(true)

	store := engine.ctx
	engine.ctx = failingRunsRead{Context: store, from: "flow.(*Client).requireNotReplaced", armed: &failing}

	err := engine.asClient().requireNotReplaced(testRound, run{})

	require.ErrorContains(t, err, "the store failed")

	engine.ctx = store
}

// A refused start that cannot read the run of the round is an error of the read.
func TestResume_ARefusedStartWhoseRoundCannotBeReadIsAnError(t *testing.T) {
	t.Parallel()

	_, engine, _ := sleepingEngine(t)

	var failing atomic.Bool

	failing.Store(true)

	store := engine.ctx
	engine.ctx = failingRunsRead{Context: store, from: "flow.(*Client).replacedFailure", armed: &failing}

	err := engine.asClient().replacedFailure(errRunFailed, run{}, testRound)

	require.ErrorContains(t, err, "the store failed")

	engine.ctx = store
}
