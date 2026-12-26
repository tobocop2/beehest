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
		"only skipped checks":   {[]model.Check{{Name: "a", Bucket: model.CheckSkipping}, {Name: "a", Bucket: model.CheckSkipping}}, []string{"a"}, []string{"a"}},
		"skipped then passed":   {[]model.Check{{Name: "a", Bucket: model.CheckSkipping}, {Name: "a", Bucket: model.CheckPass}}, []string{"a"}, []string{}},
		"passed then skipped":   {[]model.Check{{Name: "a", Bucket: model.CheckPass}, {Name: "a", Bucket: model.CheckSkipping}}, []string{"a"}, []string{}},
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

	run := func(event, name, workflow string, bucket model.CheckBucket) model.Check {
		return model.Check{Name: name, Workflow: workflow, Event: event, Bucket: bucket}
	}
	own := run("pull_request", "test", "ci", model.CheckPass)
	target := run("pull_request_target", "test", "ci", model.CheckPass)
	skipped := run("pull_request", "test", "ci", model.CheckSkipping)
	tag := run("push", "publish", "release", model.CheckCancel)
	same := run("push", "test", "ci", model.CheckCancel)
	required, requiredSame := tag, same
	required.Required, requiredSame.Required = true, true

	cases := map[string]struct {
		checks  []model.Check
		require []string
		aside   []model.Check
	}{
		"a canceled run of a tag":                        {[]model.Check{own, tag}, nil, []model.Check{tag}},
		"a canceled push run of the same check":          {[]model.Check{same, own}, nil, []model.Check{same}},
		"a required push run beside a passed run":        {[]model.Check{own, requiredSame}, nil, []model.Check{requiredSame}},
		"a required push run beside a skipped run":       {[]model.Check{skipped, requiredSame}, nil, nil},
		"a push run beside a skipped run":                {[]model.Check{skipped, same}, nil, []model.Check{same}},
		"a canceled run that the forge requires":         {[]model.Check{own, required}, nil, nil},
		"a canceled run that the call requires":          {[]model.Check{own, tag}, []string{"publish"}, nil},
		"a required run beside a target run":             {[]model.Check{target, requiredSame}, nil, nil},
		"a head with a target run only":                  {[]model.Check{target, same}, nil, nil},
		"the same name in another workflow":              {[]model.Check{own, run("push", "test", "nightly", model.CheckFail)}, nil, nil},
		"CI that runs on a push only":                    {[]model.Check{run("push", "test", "ci", model.CheckPass), tag}, nil, nil},
		"a status and a canceled push run":               {[]model.Check{{Name: "beehest/gate", Bucket: model.CheckPass}, tag}, nil, nil},
		"a canceled status with no event":                {[]model.Check{own, {Name: "ext", Bucket: model.CheckCancel}}, nil, nil},
		"a canceled run of the pull request":             {[]model.Check{own, run("pull_request_target", "lint", "", model.CheckCancel)}, nil, nil},
		"a canceled run of a review comment":             {[]model.Check{own, run("pull_request_review_comment", "bot", "", model.CheckCancel)}, nil, nil},
		"a run of a review event is of the pull request": {[]model.Check{run("pull_request_review", "r", "", model.CheckPass), tag}, nil, []model.Check{tag}},
		"a failed push run beside a passed run":          {[]model.Check{own, run("push", "test", "ci", model.CheckFail)}, nil, nil},
		"a running push run beside a passed run":         {[]model.Check{own, run("push", "test", "ci", model.CheckPending)}, nil, nil},
		"a timed out tag run beside a passed run":        {[]model.Check{own, run("release", "test", "ci", model.CheckFail)}, nil, nil},
		"a failed push run beside a target run":          {[]model.Check{target, run("push", "test", "ci", model.CheckFail)}, nil, nil},
		"a running push run beside a target run":         {[]model.Check{target, run("push", "test", "ci", model.CheckPending)}, nil, nil},
		"a timed out tag run beside a target run":        {[]model.Check{target, run("release", "test", "ci", model.CheckFail)}, nil, nil},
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

func TestCheckTally_TheVerdictIsPassedOnlyWhenACheckPassedAndNothingBlocks(t *testing.T) {
	t.Parallel()

	pass, fail, pend, skip := model.Check{Name: "p", Bucket: model.CheckPass}, model.Check{Name: "f", Bucket: model.CheckFail}, model.Check{Name: "w", Bucket: model.CheckPending}, model.Check{Name: "s", Bucket: model.CheckSkipping}

	cases := map[string]struct {
		checks  []model.Check
		require []string
		want    model.CheckVerdict
	}{
		"no check":                              {nil, nil, model.ChecksNone},
		"no check of a required name":           {nil, []string{"p"}, model.ChecksMissing},
		"only skipped":                          {[]model.Check{skip}, nil, model.ChecksSkipped},
		"a required name is skipped":            {[]model.Check{pass, skip}, []string{"s"}, model.ChecksMissing},
		"a passed one beside a skipped one":     {[]model.Check{pass, skip}, []string{"p"}, model.ChecksPassed},
		"a pending one outranks a missing name": {[]model.Check{pass, pend}, []string{"s"}, model.ChecksPending},
		"a failed one outranks a pending one":   {[]model.Check{pend, fail, pass}, []string{"s"}, model.ChecksFailed},
	}
	for name, one := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, one.want, model.TallyChecks(one.checks, one.require).Verdict())
		})
	}
}

func TestCheck_OnlyABareStatusWithAnEngineNameHasAnEngineName(t *testing.T) {
	t.Parallel()

	assert.True(t, model.Check{Name: model.ContextGate}.HasEngineName())
	assert.True(t, model.Check{Name: model.ContextReview}.HasEngineName())
	assert.False(t, model.Check{Name: "build"}.HasEngineName())
	assert.False(t, model.Check{Name: model.ContextGate, Workflow: "ci"}.HasEngineName(), "a check run")
	assert.False(t, model.Check{Name: model.ContextGate, Link: "https://ci.example/1"}.HasEngineName(), "a status of another system")
}
