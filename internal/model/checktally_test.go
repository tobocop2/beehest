package model_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

func TestTallyChecks_EveryBucketLandsInItsOwnList(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		bucket                            model.CheckBucket
		passed, failed, pending, skipping int
	}{
		"a pass":            {model.CheckPass, 1, 0, 0, 0},
		"a failure":         {model.CheckFail, 0, 1, 0, 0},
		"a cancel":          {model.CheckCancel, 0, 1, 0, 0},
		"a pending check":   {model.CheckPending, 0, 0, 1, 0},
		"a skipped check":   {model.CheckSkipping, 0, 0, 0, 1},
		"an unknown bucket": {model.CheckBucket("surprise"), 0, 1, 0, 0},
		"no bucket":         {model.CheckBucket(""), 0, 1, 0, 0},
	}
	for name, one := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := model.TallyChecks([]model.Check{{Name: "a", Bucket: one.bucket}}, nil)

			assert.Equal(t, one.passed, got.Passed)
			assert.Len(t, got.Failed, one.failed)
			assert.Len(t, got.Pending, one.pending)
			assert.Len(t, got.Skipped, one.skipping)
			assert.Equal(t, 1, got.Total())
		})
	}
}

func TestTallyChecks_TheListsKeepTheOrderOfTheChecks(t *testing.T) {
	t.Parallel()

	got := model.TallyChecks([]model.Check{
		{Name: "a", Bucket: model.CheckFail},
		{Name: "b", Bucket: model.CheckPass},
		{Name: "c", Bucket: model.CheckCancel},
		{Name: "d", Bucket: model.CheckPending},
		{Name: "e", Bucket: model.CheckSkipping},
		{Name: "f", Bucket: model.CheckPending},
		{Name: "g", Bucket: model.CheckSkipping},
	}, nil)

	assert.Equal(t, []model.Check{{Name: "a", Bucket: model.CheckFail}, {Name: "c", Bucket: model.CheckCancel}}, got.Failed)
	assert.Equal(t, []model.Check{{Name: "d", Bucket: model.CheckPending}, {Name: "f", Bucket: model.CheckPending}}, got.Pending)
	assert.Equal(t, []model.Check{{Name: "e", Bucket: model.CheckSkipping}, {Name: "g", Bucket: model.CheckSkipping}}, got.Skipped)
	assert.Equal(t, 7, got.Total())
}

func TestTallyChecks_ARequiredNameWithNoCheckIsMissingOnce(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		checks  []model.Check
		require []string
		want    []string
	}{
		"no require":            {[]model.Check{{Name: "a"}}, nil, []string{}},
		"no checks":             {nil, []string{"b"}, []string{"b"}},
		"a name asked twice":    {[]model.Check{{Name: "a"}}, []string{"b", "b", "a"}, []string{"b"}},
		"a failed check":        {[]model.Check{{Name: "a", Bucket: model.CheckFail}}, []string{"a"}, []string{}},
		"the order of the call": {nil, []string{"z", "y"}, []string{"z", "y"}},
	}
	for name, one := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, one.want, model.TallyChecks(one.checks, one.require).Missing)
		})
	}
}
