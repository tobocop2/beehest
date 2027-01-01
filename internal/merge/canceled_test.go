package merge_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

func TestChecks_ARefusalSaysWhyACanceledRunCounts(t *testing.T) {
	t.Parallel()

	const start = "        A canceled run counts as failed here: "

	failed := func(causes ...model.CancelCause) []model.Check {
		checks := []model.Check{{Name: "ok", Bucket: model.CheckPass}}
		for _, cause := range causes {
			checks = append(checks, model.Check{Name: "job", Bucket: model.CheckFail, Cause: cause})
		}

		return checks
	}

	for name, one := range map[string]struct {
		checks []model.Check
		line   string
	}{
		"at the time limit": {failed(model.CancelTimeLimit), start + "1 at the time limit of the job."},
		"unread":            {failed(model.CancelUnread), start + "1 whose reason for the cancel cannot be read."},
		"both":              {failed(model.CancelUnread, model.CancelTimeLimit, ""), start + "1 at the time limit of the job, 1 whose reason for the cancel cannot be read."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := newWorld(t)
			w.checks = one.checks
			result := w.run(request())

			assert.Equal(t, merge.Refused, result.Stop)
			assert.Contains(t, result.Lines, one.line)
		})
	}
}

func TestChecks_ARefusalWithNoCanceledRunNamesNoCause(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.checks = []model.Check{{Name: "test", Bucket: model.CheckFail}}

	assert.NotContains(t, all(w.run(request())), "canceled run")
}
