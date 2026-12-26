package merge_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

// oldRun and newRun are the links of a check of the draft and of the same check on the ready pull request.
const (
	oldRun = "https://x/run/1"
	newRun = "https://x/run/2"
)

// ciCheck is a check of the workflow ci with the bucket and the link.
func ciCheck(bucket model.CheckBucket, link string) model.Check {
	return model.Check{Name: "test", Workflow: "ci", Bucket: bucket, Link: link}
}

// ownDraft is a request for the draft of the run, with an intent that read the draft and the links of its checks.
func ownDraft(links ...string) merge.Request {
	req := request()
	req.OwnDraft = pr
	req.Intent = &merge.Intent{PR: pr, Head: sha, Base: "main", State: "OPEN", Time: intentTime, Draft: true, Checks: links}

	return req
}

func TestRun_ADraftWithSkippedChecksIsMarkedReadyAndNeverMergedInTheSameCall(t *testing.T) {
	t.Parallel()

	gate := model.Check{Name: model.ContextGate, Bucket: model.CheckPass}

	for name, checks := range map[string][]model.Check{
		"only a skipped check":                       {ciCheck(model.CheckSkipping, oldRun)},
		"a skipped check and a status of the engine": {ciCheck(model.CheckSkipping, oldRun), gate},
		"a passed check":                             {ciCheck(model.CheckPass, oldRun)},
		"no check":                                   nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := newWorld(t).set(t, map[string]any{"isDraft": true})
			later := pullJSON(t, nil)
			w.later, w.checks = &later, checks
			result := w.run(ownDraft(oldRun))

			assert.Equal(t, merge.Refused, result.Stop)
			assert.Equal(t, merge.Readied, result.Reason, all(result))
			assert.Equal(t, []string{"SetDraft 5 false"}, w.writes)
		})
	}
}

func TestRun_ADraftWhoseChecksAreNotReadyForTheMarkStaysADraft(t *testing.T) {
	t.Parallel()

	noDraft := ownDraft()
	noDraft.Intent.Draft = false

	for name, one := range map[string]struct {
		checks []model.Check
		req    merge.Request
		reason merge.Reason
	}{
		"a failed check":                       {[]model.Check{ciCheck(model.CheckFail, oldRun)}, ownDraft(), merge.Plain},
		"a running check":                      {[]model.Check{ciCheck(model.CheckPending, oldRun)}, ownDraft(), merge.Transient},
		"a check skipped after the intent":     {[]model.Check{ciCheck(model.CheckSkipping, newRun)}, ownDraft(oldRun), merge.Transient},
		"a check that passed after the intent": {[]model.Check{ciCheck(model.CheckPass, newRun)}, ownDraft(oldRun), merge.Transient},
		"a draft that the intent did not see":  {[]model.Check{ciCheck(model.CheckPass, oldRun)}, noDraft, merge.Transient},
		"an unseen draft with no check":        {nil, noDraft, merge.Transient},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := newWorld(t).set(t, map[string]any{"isDraft": true})
			w.checks = one.checks
			result := w.run(one.req)

			assert.Equal(t, merge.Refused, result.Stop)
			assert.Equal(t, one.reason, result.Reason, all(result))
			assert.Empty(t, w.writes)
		})
	}
}

func TestRun_AFailedReadOfTheChecksRightBeforeTheReadyMarkLeavesADraft(t *testing.T) {
	t.Parallel()

	w := newWorld(t).set(t, map[string]any{"isDraft": true})
	w.checksFailAt = 2
	result := w.run(ownDraft())

	assert.Equal(t, 2, w.checkReads, "the guards read the checks once, and the mark reads them again")
	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, merge.Transient, result.Reason, all(result))
	assert.Contains(t, all(result), "REFUSE: cannot read the checks for #5")
	assert.Empty(t, w.writes)
}

func TestRun_ACrashAfterTheReadyMarkMakesNoSecondMarkAndNoMerge(t *testing.T) {
	t.Parallel()

	for name, check := range map[string]model.Check{
		"the skipped check of the draft": ciCheck(model.CheckSkipping, oldRun),
		"a new run that goes on":         ciCheck(model.CheckPending, newRun),
		"a new run that failed":          ciCheck(model.CheckFail, newRun),
	} {
		w := newWorld(t)
		w.checks = []model.Check{check}
		result := w.run(ownDraft(oldRun))

		assert.Equal(t, merge.Readied, result.Reason, "%s: %s", name, all(result))
		assert.Empty(t, w.writes, name)
	}
}

func TestAwait_JudgesTheChecksOfTheReadyPullRequest(t *testing.T) {
	t.Parallel()

	const (
		pass, fail, pend, skip = model.CheckPass, model.CheckFail, model.CheckPending, model.CheckSkipping
	)

	done := merge.Result{Stop: merge.Done}
	wait := merge.Result{Stop: merge.Refused, Reason: merge.Readied}
	plain := merge.Result{Stop: merge.Refused}
	later := merge.Result{Stop: merge.Refused, Reason: merge.Transient}
	gate := model.Check{Name: model.ContextGate, Bucket: pass}
	mayStay := model.Check{Name: "docs", Workflow: "docs", Bucket: skip, Link: oldRun}
	newStay := model.Check{Name: "docs", Workflow: "docs", Bucket: skip, Link: newRun}

	for name, one := range map[string]struct {
		checks           []model.Check
		set              func(*merge.Request)
		start, run, last merge.Result
	}{
		"a new run passed":                         {[]model.Check{ciCheck(pass, newRun)}, nil, wait, done, done},
		"a new run failed":                         {[]model.Check{ciCheck(fail, newRun)}, nil, plain, plain, plain},
		"a new run goes on":                        {[]model.Check{ciCheck(pend, newRun)}, nil, wait, wait, later},
		"the new run is not listed yet":            {[]model.Check{ciCheck(skip, oldRun)}, nil, wait, plain, plain},
		"no check at all":                          {nil, nil, wait, plain, plain},
		"only a status of the engine":              {[]model.Check{gate}, nil, wait, plain, plain},
		"a pass beside a skipped check of a draft": {[]model.Check{{Name: "lint", Bucket: pass}, ciCheck(skip, oldRun)}, nil, wait, plain, plain},
		"an old pass beside no skipped check":      {[]model.Check{ciCheck(pass, oldRun)}, nil, wait, done, done},
		"an old pass beside a check that may skip": {[]model.Check{ciCheck(pass, oldRun), mayStay}, func(r *merge.Request) { r.MaySkip = []string{"docs"} }, wait, done, done},
		"only a new check that may skip":           {[]model.Check{newStay}, func(r *merge.Request) { r.MaySkip = []string{"docs"} }, wait, plain, plain},
		"a pass beside a new skipped check":        {[]model.Check{{Name: "lint", Bucket: pass}, ciCheck(skip, newRun)}, nil, wait, done, done},
		"no check in a project that needs none":    {nil, func(r *merge.Request) { r.AllowNoChecks, r.Intent.Checks = true, nil }, done, done, done},
		"no check any more where none is needed":   {nil, func(r *merge.Request) { r.AllowNoChecks = true }, wait, done, done},
		"a new skip in a project that needs none":  {[]model.Check{ciCheck(skip, newRun)}, func(r *merge.Request) { r.AllowNoChecks = true }, wait, done, done},
		"an old skip in a project that needs none": {[]model.Check{ciCheck(skip, oldRun)}, func(r *merge.Request) { r.AllowNoChecks = true }, wait, done, done},
		"a run in a project that needs none":       {[]model.Check{ciCheck(pend, newRun)}, func(r *merge.Request) { r.AllowNoChecks = true }, wait, wait, later},
		"an Actions check when CI runs once":       {[]model.Check{ciCheck(skip, oldRun)}, func(r *merge.Request) { r.LaneOfCIOnce = true }, done, done, done},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for stage, want := range map[merge.Stage]merge.Result{merge.StageStart: one.start, merge.StageRun: one.run, merge.StageLast: one.last} {
				w, req := newWorld(t), ownDraft(oldRun)
				w.checks = one.checks

				if one.set != nil {
					one.set(&req)
				}

				got := merge.Await(context.Background(), w, req, stage)

				assert.Equal(t, want.Stop, got.Stop, "stage %d: %s", stage, all(got))
				assert.Equal(t, want.Reason, got.Reason, "stage %d: %s", stage, all(got))
				assert.Empty(t, w.writes, "the read writes nothing")
			}
		})
	}
}

// actionsJob is a check of a job of a workflow, with a link that names the run and the job as GitHub writes it.
func actionsJob(workflow, name string, bucket model.CheckBucket, run, job int) model.Check {
	return model.Check{Name: name, Workflow: workflow, Bucket: bucket, Event: "pull_request", Link: fmt.Sprintf("https://github.com/o/r/actions/runs/%d/job/%d", run, job)}
}

// waited is the verdict of each stage of the wait for a pull request that had the checks of draft and now has the checks of ready.
func waited(t *testing.T, draft, ready []model.Check) map[merge.Stage]string {
	t.Helper()

	facts := model.PullFacts{Number: pr, State: "OPEN", Head: sha, Base: "main", Draft: true}
	intent := merge.NewIntent(facts, draft, "tree0", intentTime)
	got := map[merge.Stage]string{}

	for _, stage := range []merge.Stage{merge.StageStart, merge.StageRun, merge.StageLast} {
		w, req := newWorld(t), ownDraft()
		w.checks, req.Intent = ready, &intent

		switch result := merge.Await(context.Background(), w, req, stage); {
		case result.Stop == merge.Done:
			got[stage] = "merge"
		case result.Reason == merge.Readied:
			got[stage] = "wait"
		default:
			got[stage] = "refuse"
		}
	}

	return got
}

// The names are those of the CI of this repository, where no job runs on a draft, and of ag-grid/ag-grid, which skips one matrix job. GitHub keeps the skipped check
// of a matrix job under the name with the open expression, because the jobs that run have other names.
func TestAwait_TheNewChecksOfAWorkflowAnswerForItsSkippedCheckOfTheDraft(t *testing.T) {
	t.Parallel()

	const pass, pend, skip = model.CheckPass, model.CheckPending, model.CheckSkipping

	afterTheStart := func(verdict string) map[merge.Stage]string {
		return map[merge.Stage]string{merge.StageStart: "wait", merge.StageRun: verdict, merge.StageLast: verdict}
	}

	shards := actionsJob("CI", "test-shards (${{ matrix.slice }})", skip, 1, 12)
	ownCI := []model.Check{actionsJob("CI", "check", skip, 1, 11), shards, actionsJob("CI", "test", skip, 1, 13)}
	matrix := actionsJob("CI", "Framework Package Tests (${{ matrix.framework }})", skip, 3, 32)
	inFull := []model.Check{actionsJob("CI", "Build", pass, 3, 31), matrix, actionsJob("CI", "e2e Tests (0)", pass, 3, 33)}
	unexpanded := model.Check{Name: "CI / shards (${{ matrix.n }}) (pull_request)", Bucket: skip, Link: "/o/r/actions/runs/7/jobs/1"}
	label := actionsJob("Labels", "label", pass, 2, 41)

	for name, one := range map[string]struct {
		draft, ready []model.Check
		want         map[merge.Stage]string
	}{
		"this repository: the new run passed": {
			ownCI, []model.Check{actionsJob("CI", "check", pass, 2, 21), shards, actionsJob("CI", "test-shards (1/9)", pass, 2, 22), actionsJob("CI", "test", pass, 2, 24)}, afterTheStart("merge"),
		},
		"this repository: a shard of the new run goes on": {
			ownCI,
			[]model.Check{actionsJob("CI", "check", pass, 2, 21), shards, actionsJob("CI", "test-shards (1/9)", pend, 2, 22), ownCI[2]},
			map[merge.Stage]string{merge.StageStart: "wait", merge.StageRun: "wait", merge.StageLast: "refuse"},
		},
		"this repository: nothing new started":                     {ownCI, ownCI, afterTheStart("refuse")},
		"this repository: only another workflow started":           {ownCI, append([]model.Check{label}, ownCI...), afterTheStart("refuse")},
		"a full CI on the draft, and nothing starts on ready":      {inFull, inFull, afterTheStart("refuse")},
		"a full CI on the draft that passed, and no skipped check": {inFull[:1], inFull[:1], afterTheStart("merge")},
		"a pass on the draft, and the full CI is listed late": {
			[]model.Check{label},
			[]model.Check{label, actionsJob("CI", "test", pend, 4, 54)},
			map[merge.Stage]string{merge.StageStart: "wait", merge.StageRun: "wait", merge.StageLast: "refuse"},
		},
		"Forgejo: only another workflow started": {
			[]model.Check{unexpanded}, []model.Check{unexpanded, {Name: "Labels / label (pull_request)", Bucket: pass, Link: "/o/r/actions/runs/9/jobs/0"}}, afterTheStart("refuse"),
		},
		"a full CI on the draft that runs again on ready": {
			inFull, []model.Check{actionsJob("CI", "Build", pass, 4, 51), actionsJob("CI", matrix.Name, skip, 4, 52), actionsJob("CI", "e2e Tests (0)", pass, 4, 53)}, afterTheStart("merge"),
		},
		"Forgejo: bare statuses with the link of the run": {
			[]model.Check{{Name: "CI / test (pull_request)", Bucket: skip, Link: "/o/r/actions/runs/7/jobs/0"}, unexpanded},
			[]model.Check{{Name: "CI / test (pull_request)", Bucket: pass, Link: "/o/r/actions/runs/8/jobs/0"}, unexpanded},
			afterTheStart("merge"),
		},
	} {
		assert.Equal(t, one.want, waited(t, one.draft, one.ready), name)
	}
}

// The forge does not say which checks are still to come. So a job that ends early never ends the time to start: the tests can be listed after it.
func TestAwait_AJobThatEndsEarlyDoesNotEndTheTimeToStart(t *testing.T) {
	t.Parallel()

	const (
		pass, skip = model.CheckPass, model.CheckSkipping
		listed     = 4
		ended      = 6
		wholeStart = 9
	)

	lint, label := actionsJob("Lint", "lint", pass, 1, 11), actionsJob("Labels", "label", pass, 2, 21)
	docs, docsAgain := actionsJob("Docs", "docs", skip, 1, 12), actionsJob("Docs", "docs", skip, 2, 22)
	second := actionsJob("CI", "test", model.CheckPending, 3, 31)

	for name, one := range map[string]struct {
		draft, ready []model.Check
		tests        model.Check
	}{
		"a label job passed, and the draft had no check":    {nil, []model.Check{label}, second},
		"a label job passed, and the draft had a pass":      {[]model.Check{lint}, []model.Check{lint, label}, second},
		"a label job was skipped beside an old pass":        {[]model.Check{lint}, []model.Check{lint, actionsJob("Labels", "label", skip, 2, 21)}, second},
		"a named check was skipped again beside a pass":     {[]model.Check{lint, docs}, []model.Check{lint, docsAgain}, second},
		"the tests are a status of another service":         {[]model.Check{lint}, []model.Check{lint, label}, model.Check{Name: "buildkite/tests", Bucket: model.CheckPending, Link: "https://buildkite/1"}},
		"the second workflow is listed beside a full first": {[]model.Check{docs}, []model.Check{docsAgain, label}, second},
	} {
		intent := merge.NewIntent(model.PullFacts{Number: pr, State: "OPEN", Head: sha, Base: "main", Draft: true}, one.draft, "tree0", intentTime)

		for minute := 1; minute <= wholeStart; minute++ {
			w, req := newWorld(t), ownDraft()
			w.checks, req.Intent, req.MaySkip = slices.Clone(one.ready), &intent, []string{"docs"}
			want := merge.Readied

			if minute >= ended {
				one.tests.Bucket, want = model.CheckFail, merge.Plain
			}

			if minute >= listed {
				w.checks = append(w.checks, one.tests)
			}

			got := merge.Await(context.Background(), w, req, merge.StageStart)

			assert.Equal(t, merge.Refused, got.Stop, "%s, minute %d: %s", name, minute, all(got))
			assert.Equal(t, want, got.Reason, "%s, minute %d: %s", name, minute, all(got))
		}
	}
}

func TestAwait_TheRefusalOfChecksThatStayedSkippedNamesThemAndTheWaysOut(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.checks = []model.Check{{Name: "lint", Bucket: model.CheckPass}, ciCheck(model.CheckSkipping, oldRun)}
	result := merge.Await(context.Background(), w, ownDraft(oldRun), merge.StageRun)
	refusal := strings.Join(result.Refusal, "\n")

	assert.Contains(t, refusal, "REFUSE: CI skipped checks on the draft #5 and did not start their workflow when it was marked ready: 1. The run record names them.")
	assert.Contains(t, refusal, "list their names in `allow_no_checks` in the `vars` of the project")
	assert.Contains(t, refusal, "If the forge has the type ready_for_review for a pull_request event, add it.")
	assert.NotContains(t, refusal, "stayed skipped: test", "a comment carries no name that another account can write")
	assert.Contains(t, result.Lines, "checks that stayed skipped: test", "the run record names the checks")
}

func TestAwait_TheRefusalOfAPullRequestOnWhichCIDidNotStartSaysWhatToDo(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.checks = []model.Check{ciCheck(model.CheckSkipping, oldRun)}
	text := all(merge.Await(context.Background(), w, ownDraft(oldRun), merge.StageRun))

	assert.Contains(t, text, "REFUSE: CI did not run on #5 after it was marked ready: no check passed (1 reported).")
	assert.Contains(t, text, "A conflict with the base can stop CI.")
	assert.Contains(t, text, "ready_for_review")
	assert.Contains(t, text, "set `allow_no_checks` to True")
}

func TestAwait_APullRequestThatIsNotTheReadyOneAnyMoreIsRefused(t *testing.T) {
	t.Parallel()

	for name, over := range map[string]map[string]any{
		"another head": {"headRefOid": moved},
		"a draft":      {"isDraft": true},
		"closed":       {"state": "CLOSED"},
	} {
		result := merge.Await(context.Background(), newWorld(t).set(t, over), ownDraft(), merge.StageStart)

		assert.Equal(t, merge.Refused, result.Stop, name)
		assert.Equal(t, merge.Plain, result.Reason, name)
	}
}

func TestAwait_AReadThatFailsKeepsTheWaitOpenUntilTheLastRead(t *testing.T) {
	t.Parallel()

	for _, method := range []string{"PRView", "PRChecks"} {
		w := newWorld(t)
		w.fails[method] = true

		assert.Equal(t, merge.Readied, merge.Await(context.Background(), w, ownDraft(), merge.StageRun).Reason, method)
		assert.Equal(t, merge.Transient, merge.Await(context.Background(), w, ownDraft(), merge.StageLast).Reason, method)
	}
}
