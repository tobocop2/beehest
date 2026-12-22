package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/flow"
)

// The dollars of the recordings of Claude Code: talk-turns.jsonl is the first run of a session, and talk-resumed.jsonl is the run that resumed the session.
const (
	firstRunCost   = 0.00345457
	resumedRunCost = 0.00028698
	sessionCost    = 0.00374155
)

// costOfResumed feeds the lines through the tap of a run that resumes a session with paid dollars on record, and returns the cost of the run.
func costOfResumed(t *testing.T, lines string, paid float64) agent.Spend {
	t.Helper()

	tap := agents{}.tapOf(claude.New(nil), flow.AgentRequest{Resume: "s", Paid: func(string) float64 { return paid }}, "", "")
	_, err := tap.Write([]byte(lines))
	require.NoError(t, err)

	return tap.spent("m", 0)
}

func TestSessionTap_ARunThatResumesARecordedSessionCostsTheReportedTotalLessWhatIsOnRecord(t *testing.T) {
	t.Parallel()

	recorded := recordedLines(t, filepath.Join("..", "..", "internal", "agent", "claude", "testdata"), "talk-resumed.jsonl")
	older := strings.ReplaceAll(recorded, `"model_usage_since_last_result"`, `"not_reported"`)

	for name, test := range map[string]struct {
		lines      string
		paid, want float64
	}{
		"the_earlier_run_is_on_record":             {lines: recorded, paid: firstRunCost, want: resumedRunCost},
		"no_earlier_cost_is_on_record":             {lines: recorded, want: sessionCost},
		"a_lost_run_left_a_part_with_no_record":    {lines: recorded, paid: 0.003, want: sessionCost - 0.003},
		"more_is_on_record_than_the_session_holds": {lines: recorded, paid: 1, want: resumedRunCost},
		"an_older_cli_reports_no_cost_of_a_turn":   {lines: older, paid: firstRunCost, want: sessionCost},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			spend := costOfResumed(t, test.lines, test.paid)

			assert.InDelta(t, test.want, spend.Cost, 1e-12)
			assert.False(t, spend.Unknown)
			assert.False(t, spend.Estimated)
		})
	}
}

func TestSessionTap_AResumedRunOfSeveralTurnsCostsAtLeastTheSumOfItsTurns(t *testing.T) {
	t.Parallel()

	turn := func(total, own string) string {
		return `{"type":"result","total_cost_usd":` + total + `,"model_usage_since_last_result":` + own + "}\n"
	}
	first, second := turn("5.5", `{"a":{"costUSD":0.25},"b":{"costUSD":0.25}}`), turn("6", `{"a":{"costUSD":0.5}}`)

	assert.InDelta(t, 1.0, costOfResumed(t, first+second, 5).Cost, 1e-12, "the session cost 5 before the run")
	assert.InDelta(t, 1.0, costOfResumed(t, first+second, 50).Cost, 1e-12, "both turns count, whatever is on record")
	assert.InDelta(t, 6.0, costOfResumed(t, turn("5.5", "null")+second, 5).Cost, 1e-12, "one turn with no cost of its own: the total counts in full")
	assert.InDelta(t, 0.0, costOfResumed(t, turn("5", "{}"), 5).Cost, 1e-12, "a turn that used no model costs nothing")
}

func TestAgents_TheCostOnRecordIsReadForTheSessionThatTheRunResumes(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		lost, transcript bool
		resume           string
		want             []string
	}{
		"a_lost_run_that_resumes":               {lost: true, transcript: true, resume: "old", want: []string{"s-lost"}},
		"the_resume_keyword":                    {resume: "old", want: []string{"old"}},
		"a_lost_run_that_starts_a_new_session":  {lost: true},
		"a_run_that_follows_and_resumes_no_run": {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, req := lostFixture(t, resumeAdapter{})
			req.Resume = test.resume

			if !test.lost {
				req.Lost = nil
			}

			if test.transcript {
				require.NoError(t, os.WriteFile(filepath.Join(f.agents.runners[0].ConfigDir, "s-lost.jsonl"), []byte("{}\n"), 0o600))
			}

			var asked []string

			req.Paid = func(session string) float64 {
				asked = append(asked, session)

				return 0
			}

			_, err := f.agents.Run(t.Context(), req)

			require.NoError(t, err)
			assert.Equal(t, test.want, asked)
		})
	}
}
