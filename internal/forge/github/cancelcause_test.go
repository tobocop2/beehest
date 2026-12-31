package github_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

func TestPRChecks_ACanceledRunThatCountsCarriesItsCause(t *testing.T) {
	t.Parallel()

	const (
		path = "repos/owner/name/check-runs/7/annotations?per_page=100"
		rows = `[{"name":"test","bucket":"pass","workflow":"ci","event":"pull_request"},` +
			`{"name":"test","bucket":"cancel","workflow":"ci","event":"push","link":"https://github.com/owner/name/actions/runs/1/job/7"}]`
	)

	for name, one := range map[string]struct {
		answer model.CommandResult
		want   model.CancelCause
	}{
		"at the time limit":    {model.CommandResult{Stdout: `[[{"message":"The job has exceeded the maximum execution time of 6h0m0s"}]]`}, model.CancelTimeLimit},
		"the read fails":       {model.CommandResult{ExitCode: 1, Stderr: "HTTP 502"}, model.CancelUnread},
		"canceled by a person": {model.CommandResult{Stdout: `[[{"message":"The operation was canceled."}]]`}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := proctest.Always(model.CommandResult{Stdout: rows})
			run.PlanResult(model.CommandResult{Stdout: "[]"}, "--required")
			run.PlanResult(one.answer, path)

			got, err := newForge(t, repo, run).PRChecks(context.Background(), 4)

			require.NoError(t, err)
			require.Len(t, got, 2)
			assert.Equal(t, one.want, got[1].Cause)
		})
	}
}
