package model_test

import (
	"slices"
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

func TestTallyChecks_ARunOfAnotherEventCountsOnlyWhenItIsACheckOfThePullRequest(t *testing.T) {
	t.Parallel()

	own := model.Check{Name: "test", Workflow: "ci", Event: "pull_request", Bucket: model.CheckPass}
	other := func(name, workflow string, bucket model.CheckBucket) model.Check {
		return model.Check{Name: name, Workflow: workflow, Event: "push", Bucket: bucket}
	}
	tag := other("publish", "release", model.CheckCancel)
	required := tag
	required.Required = true
	skipped := own
	skipped.Bucket = model.CheckSkipping

	cases := map[string]struct {
		checks  []model.Check
		require []string
		aside   []model.Check
	}{
		"a canceled run of a tag":                 {[]model.Check{own, tag}, nil, []model.Check{tag}},
		"a failed push run of another check":      {[]model.Check{own, other("lint", "ci", model.CheckFail)}, nil, nil},
		"a failed push run of the same check":     {[]model.Check{own, other("test", "ci", model.CheckFail)}, nil, []model.Check{other("test", "ci", model.CheckFail)}},
		"the same name in another workflow":       {[]model.Check{own, other("test", "nightly", model.CheckFail)}, nil, nil},
		"the pull request run skipped the check":  {[]model.Check{skipped, other("test", "ci", model.CheckFail)}, nil, nil},
		"a canceled run that the forge requires":  {[]model.Check{own, required}, nil, nil},
		"a canceled run that the call requires":   {[]model.Check{own, tag}, []string{"publish"}, nil},
		"CI that runs on a push only":             {[]model.Check{other("test", "ci", model.CheckPass), tag}, nil, nil},
		"a status and a canceled push run":        {[]model.Check{{Name: "beehest/gate", Bucket: model.CheckPass}, tag}, nil, nil},
		"a canceled status with no event":         {[]model.Check{own, {Name: "ext", Bucket: model.CheckCancel}}, nil, nil},
		"a canceled run of the pull request":      {[]model.Check{own, {Name: "lint", Event: "pull_request_target", Bucket: model.CheckCancel}}, nil, nil},
		"a run of a review event counts for both": {[]model.Check{{Name: "r", Event: "pull_request_review", Bucket: model.CheckPass}, tag}, nil, []model.Check{tag}},
	}
	for name, one := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			before := slices.Clone(one.checks)
			got := model.TallyChecks(one.checks, one.require)

			assert.Equal(t, one.aside, got.Aside)
			assert.Equal(t, len(one.checks)-len(one.aside), got.Total())
			assert.Equal(t, before, one.checks, "the rows of the caller do not change")
		})
	}
}
