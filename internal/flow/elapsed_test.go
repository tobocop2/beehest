package flow

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// elapsedRead names the place of a read of elapsed time in a flow test: the file, the function that holds the call, and the call.
// The call is time.Since, time.Until, Sub, Before or After on time.Now, or Eventually, Eventuallyf or EventuallyWithT. A function that has a receiver is named Type.Method.
type elapsedRead struct {
	file, function, call string
}

// readClass is the reason that a read of elapsed time cannot make a test fail from load.
type readClass string

const (
	// classHang is a bound on a hang: it is at least 20 s, and a passing test never waits for it.
	classHang readClass = "HANG"
	// classLower is a lower bound that a slow or sleeping host cannot break: a wait that a Go timer measures, or a comparison of wall readings.
	// A deadline that the store holds is on the wall clock: compare wall readings, because the monotonic clock stops while the host sleeps.
	classLower readClass = "LOWER"
	// classAbsence is a window in which something must not happen: a slow host only makes the window show less, so load cannot fail the test.
	classAbsence readClass = "ABSENCE"
	// classFake reads a fake clock or builds one, so the time is the time of the test.
	classFake readClass = "FAKE"
)

// reviewedRead is a place that the review accepted: how many calls it holds, the class, and what the call checks.
type reviewedRead struct {
	place  elapsedRead
	count  int
	class  readClass
	reason string
}

// reviewedElapsedReads is the list of every read of elapsed time that the flow tests keep. A test that decides a result on the time that a step took, or that
// orders two events with a sleep, is not on the list: it waits for an event or a count, or reads a fake clock. Add a place only with a class and a reason.
func reviewedElapsedReads() []reviewedRead {
	return []reviewedRead{
		{elapsedRead{"adaptive_test.go", "eventually", "Eventually"}, 1, classHang, "the helper of the controller tests: the bound is patience, 20 s"},
		{elapsedRead{"attempt_test.go", "resumeInsideBeat", "Eventually"}, 2, classHang, "soonBound"},
		{elapsedRead{"cancel_claim_test.go", "soon", "Eventually"}, 1, classHang, "the helper soon: the bound is soonBound"},
		{elapsedRead{"cancel_reuse_test.go", "resumeAndList", "Eventually"}, 2, classHang, "soonBound"},
		{elapsedRead{"cancelagent_test.go", "TestRun_ANewRunOfTheItemWaitsForALeftAgentOnlyUpToTheStopLimit", "time.Since"}, 2, classLower, "the wait lasts at least the stop limit; a canceled context ends it before the limit of 1 minute, which no passing test reaches"},
		{elapsedRead{"claim_attempt_test.go", "TestBeat_ARenewalOfTheEarlierAttemptThatSaysTheClaimIsGoneLeavesTheResumedRunRunning", "Eventually"}, 1, classHang, "soonBound"},
		{elapsedRead{"claimlost_test.go", "TestTrust_AHangingRenewalCannotHoldTheCancelPastTheDeadline", "time.Until"}, 1, classLower, "the time left to the deadline is at most 1 s: a slow host leaves less time"},
		{elapsedRead{"claimlost_test.go", "blockingBeats.Beat", "time.Until"}, 1, classFake, "records the time left for the test"},
		{elapsedRead{"leftatstop_test.go", "TestLaunch_AStopEndsTheWaitForTheTakeoverAndResumesNoRun", "time.Since"}, 1, classLower, "a Go timer stops the launch after that time"},
		{elapsedRead{"debounce_test.go", "TestDebounce_AStreamOfStartsCannotHoldTheRunBackBeyondTenWindows", "Sub"}, 4, classLower, "the run starts at or after the cap or the window, by readings of the wall clock"},
		{elapsedRead{"debounce_test.go", "TestDebounce_AStreamOfStartsCannotHoldTheRunBackBeyondTenWindows", "time.Since"}, 1, classHang, "eventTimeout, 3 minutes"},
		{elapsedRead{"dryrun_wait_test.go", "TestDryRun_ATimedWaitWithNoAnswerEndsOnItsDeadline", "time.Since"}, 1, classHang, "under eventTimeout"},
		{elapsedRead{"durablewait_test.go", "TestSleep_AClockThatJumpsBackDoesNotMakeTheWaitLonger", "time.Since"}, 1, classLower, "the wait lasts at least its length"},
		{elapsedRead{"enginelock_test.go", "TestEngineLock_AReleaseEndsTheTriesToTakeTheLockAgain", "time.Since"}, 1, classHang, "soonBound, 20 s"},
		{elapsedRead{"enginelock_test.go", "TestShutdown_ADatabaseThatDoesNotAnswerIsLeftAfterAShortTimeAndTheOutputSaysThatTheRunsStayOpen", "time.Since"}, 1, classHang, "soonBound, 20 s"},
		{elapsedRead{"enginelock_test.go", "TestShutdown_AnEngineWhoseDatabaseAnotherEngineTookReturnsTheReasonAndItsNextStartResumesTheRun", "time.Since"}, 1, classLower, "the launch waits at least the takeover time"},
		{elapsedRead{"enginelock_test.go", "TestLaunch_AnEngineOnPostgresWaitsBeforeItResumesOpenRunsOnly", "time.Since"}, 1, classLower, "the launch waits at least the takeover time"},
		{elapsedRead{"enginelock_test.go", "TestEngineLock_TheEndOfTheSessionIsSeenAtOnce", "time.Since"}, 2, classFake, "the clock of synctest"},
		{elapsedRead{"example_planner_test.go", "TestExamplePlanner_TheDeadlineCancelsANewWorkerThatIsStillOpen", "time.Since"}, 1, classFake, "builds a fake clock reading"},
		{elapsedRead{"example_hold_test.go", "answerHoldsWhileRunning", "After"}, 1, classHang, "eventTimeout, 3 minutes"},
		{elapsedRead{"failedstepcost_test.go", "checkStopCostResume", "Before"}, 1, classHang, "90 s"},
		{elapsedRead{"fakes_test.go", "stallLook.confirmed", "time.Since"}, 1, classFake, "the stall look interval of the wait harness"},
		{elapsedRead{"fakes_test.go", "waiting.readsOnTick", "time.Since"}, 1, classFake, "the read interval of the wait harness"},
		{elapsedRead{"fork_test.go", "forkWorld.settled", "Eventually"}, 1, classHang, "forkSettle, 20 s"},
		{elapsedRead{"fork_test.go", "forkWorld.recorded", "Eventually"}, 1, classHang, "forkSettle, 20 s"},
		{elapsedRead{"fork_test.go", "TestFork_AnOpenRunOfTheItemRefusesTheForkOfItselfAndOfAnEarlierRun", "Eventually"}, 1, classHang, "forkSettle, 20 s"},
		{elapsedRead{"forktree_test.go", "forkWorld.failed", "Eventually"}, 1, classHang, "forkSettle, 20 s"},
		{elapsedRead{"freecost_test.go", "forked", "Eventually"}, 1, classHang, "forkSettle, 20 s"},
		{elapsedRead{"freelogin_test.go", "overlap.act", "Before"}, 1, classAbsence, "the window is the event timeout when two steps must overlap, and 1 s when none may: a slow host only shows less of the window"},
		{elapsedRead{"handoff_test.go", "TestHandOff_AWatchSleepsForTheTimeOfTheClockBetweenTwoReads", "Sub"}, 1, classHang, "the recorded wake time is within 30 s of the time of the clock"},
		{elapsedRead{"hold_test.go", "runHoldItemWith", "After"}, 1, classHang, "eventTimeout, 3 minutes"},
		{elapsedRead{"lanestart_test.go", "TestLaneStart_TheSecondLaneStartsOneGapAfterTheFirst", "Sub"}, 1, classLower, "the second start is at least one gap after the first, by the start times that the store holds"},
		{elapsedRead{"lanestart_test.go", "TestLaneStart_ARetryOfALaneTakesAStartOfItsOwn", "Sub"}, 1, classLower, "the start of the retry is at least one gap after the first, by the start times that the store holds"},
		{elapsedRead{"ledgerspend_rewind_test.go", "TestSpend_AForkFromBeforeTheAgentStepWritesARowAndAForkFromAfterWritesNone", "Eventually"}, 1, classHang, "forkSettle, 20 s"},
		{elapsedRead{"migrationturn_test.go", "TestOpenClient_ACommandThatWaitsLongSaysWhatItWaitsFor", "time.Since"}, 1, classLower, "the line comes at the notice time or later: a slow host reaches it later"},
		{elapsedRead{"queueloop_test.go", "holdsItem21", "Before"}, 1, classHang, "30 s"},
		{elapsedRead{"queueloop_test.go", "TestQueueLoop_AnEngineStoppedInTheSleepAfterAFailureWakesTheResumedRunAtTheFirstWakeTimeAndStartsEachItemOnce", "Before"}, 1, classLower, "no engine runs before half the pause is left: a slow host reaches that time later"},
		{elapsedRead{"release_test.go", "TestRemoveTree_KeepsTheTreeWhenTheRemoteDoesNotAnswerInTime", "time.Since"}, 1, classHang, "the limit plus 20 s of slack"},
		{elapsedRead{"replace_claim_test.go", "TestReplace_TheClaimWaitEndsAtTheReleaseTimeWhenTheMarkOfTheEarlierAttemptStays", "time.Since"}, 1, classLower, "the wait lasts until the release time"},
		{elapsedRead{"replace_claim_test.go", "TestReplace_TheClaimWaitIgnoresTheMarkOfAnotherItemAndTheMarkOfItsOwnRun", "time.Since"}, 1, classHang, "soonBound, 20 s"},
		{elapsedRead{"replace_claim_test.go", "TestReplace_TheClaimWaitIgnoresTheMarkOfARunThatEndedWithoutACancel", "time.Since"}, 1, classHang, "soonBound, 20 s"},
		{elapsedRead{"replace_test.go", "staysTrue", "Before"}, 1, classAbsence, "reads a fact for 500 ms and fails on a false read: a slow host only makes the window cover fewer reads"},
		{elapsedRead{"requeue_test.go", "requeueEnd", "time.Until"}, 1, classHang, "gives up near the end of the test"},
		{elapsedRead{"requeue_test.go", "requeueUntil", "Before"}, 1, classHang, "near the end of the test"},
		{elapsedRead{"requeue_test.go", "requeueRound.finish", "Before"}, 1, classHang, "near the end of the test"},
		{elapsedRead{"requeue_test.go", "TestRound_TheDeadlineOfTheGatherWaitIsTheRequeueMinutesAfterTheStart", "Sub"}, 1, classFake, "the exact value of the fake clock"},
		{elapsedRead{"retry_test.go", "TestCommandRetries_TheWaitDoublesPastFiveSeconds", "Sub"}, 1, classLower, "the third wait is at least 5.5 s"},
		{elapsedRead{"retry_test.go", "TestCommandRetries_ACrashDuringTheWaitResumesTheWaitAndRunsTheNextTryOnce", "Sub"}, 1, classLower, "the resume waits at least the time left, by readings of the wall clock"},
		{elapsedRead{"sleepstep_test.go", "TestSleep_ReturnsAfterTheDurationWithTheSecondsSlept", "time.Since"}, 1, classLower, "the run slept at least the duration"},
		{elapsedRead{"sleepstep_test.go", "TestSleep_AResumeSleepsOnlyTheTimeLeft", "Sub"}, 1, classLower, "the run does not wake before its recorded time, by readings of the wall clock"},
		{elapsedRead{"stream_acceptance_test.go", "TestAcceptance853_ACursorOfTheLastCallGivesNothingNewAndDoesNotWaitForAnEndedChild", "time.Since"}, 1, classHang, "soonBound, 20 s"},
		{elapsedRead{"swarm_test.go", "waitUntil", "Before"}, 1, classHang, "eventTimeout, 3 minutes"},
		{elapsedRead{"swarmcancel_test.go", "TestGatherDeadline_ARecoveredGatherKeepsTheDeadlineThatItRecordedFirst", "time.Since"}, 1, classFake, "builds a fake clock reading"},
		{elapsedRead{"take_test.go", "TestTake_AFailedReadIsTriedAgainAndTheErrorComesAfterTheLimit", "time.Since"}, 1, classLower, "the take waits at least one poll after each failed read"},
		{elapsedRead{"take_wake_test.go", "TestTake_AWaitWithNoMessageEndsAtItsTimeAndNotAtAPoll", "Before"}, 1, classLower, "the wait does not end before its time"},
		{elapsedRead{"takeheld_test.go", "forkOpen", "Eventually"}, 1, classHang, "forkSettle, 20 s"},
		{elapsedRead{"waitforge_test.go", "TestWaitForge_PollsOnTheScheduleOfTheDesign", "Sub"}, 1, classLower, "each gap is at least its gap of the schedule"},
		{elapsedRead{"waitinbox_test.go", "waitClock.now", "time.Since"}, 1, classFake, "builds a fake clock reading"},
		{elapsedRead{"waitingitems_test.go", "placeUntil", "Before"}, 1, classHang, "placeSoon, 20 s; the 3 s in which a run must not start show less on a slow host and never fail there"},
		{elapsedRead{"waitremind_restart_test.go", "TestWaitRemind_ARestartNeitherRepeatsASentReminderNorLosesAnOwedOne", "time.Since"}, 1, classFake, "builds a fake clock reading"},
	}
}

// elapsedCall names the call when it reads elapsed time or waits for a time bound, and returns the empty text for any other call.
func elapsedCall(call *ast.CallExpr) string {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return ""
	}

	switch sel.Sel.Name {
	case "Since", "Until":
		if isPackageTime(sel.X) {
			return "time." + sel.Sel.Name
		}
	case "Before", "After":
		if slices.ContainsFunc(append([]ast.Expr{sel.X}, call.Args...), isTimeNow) {
			return sel.Sel.Name
		}
	case "Sub", "Eventually", "Eventuallyf", "EventuallyWithT":
		return sel.Sel.Name
	}

	return ""
}

// isPackageTime reports whether the expression is the name of the time package.
func isPackageTime(expr ast.Expr) bool {
	pkg, ok := expr.(*ast.Ident)

	return ok && pkg.Name == "time"
}

// isTimeNow reports whether the expression is a call of time.Now.
func isTimeNow(expr ast.Expr) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}

	sel, ok := call.Fun.(*ast.SelectorExpr)

	return ok && sel.Sel.Name == "Now" && isPackageTime(sel.X)
}

// functionName is the name of the function of a declaration. A method is named Type.Method, and the receiver may be a pointer or a generic type.
func functionName(decl *ast.FuncDecl) string {
	if decl.Recv == nil || len(decl.Recv.List) == 0 {
		return decl.Name.Name
	}

	return receiverName(decl.Recv.List[0].Type) + "." + decl.Name.Name
}

// receiverName is the type name of the receiver of a method.
func receiverName(expr ast.Expr) string {
	switch x := expr.(type) {
	case *ast.StarExpr:
		return receiverName(x.X)
	case *ast.IndexExpr:
		return receiverName(x.X)
	case *ast.IndexListExpr:
		return receiverName(x.X)
	case *ast.Ident:
		return x.Name
	}

	return ""
}

// elapsedReads counts the reads of elapsed time in the test files of the tree, for each place. A call outside a function declaration has no function.
func elapsedReads(tree fs.FS) (map[elapsedRead]int, error) {
	names, err := fs.Glob(tree, "*_test.go")
	if err != nil {
		return nil, fmt.Errorf("list the test files: %w", err)
	}

	reads := map[elapsedRead]int{}

	for _, name := range names {
		src, err := fs.ReadFile(tree, name)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}

		file, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", name, err)
		}

		for _, decl := range file.Decls {
			countReads(reads, name, decl)
		}
	}

	return reads, nil
}

// countReads adds the reads of elapsed time in one declaration of the file to reads.
func countReads(reads map[elapsedRead]int, file string, decl ast.Decl) {
	var function string

	if fn, ok := decl.(*ast.FuncDecl); ok {
		function = functionName(fn)
	}

	ast.Inspect(decl, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if name := elapsedCall(call); name != "" {
				reads[elapsedRead{file: file, function: function, call: name}]++
			}
		}

		return true
	})
}

// readDrift lists the places that hold more calls than the reviewed list allows, and the places of the list that hold fewer. Each line names the place.
func readDrift(found map[elapsedRead]int, reviewed []reviewedRead) (unlisted, stale []string) {
	allowed := map[elapsedRead]int{}

	for _, row := range reviewed {
		allowed[row.place] += row.count
	}

	for place, n := range found {
		if n > allowed[place] {
			unlisted = append(unlisted, describeDrift(place, n, allowed[place]))
		}
	}

	for place, want := range allowed {
		if found[place] < want {
			stale = append(stale, describeDrift(place, found[place], want))
		}
	}

	slices.Sort(unlisted)
	slices.Sort(stale)

	return unlisted, stale
}

// describeDrift is the line of a place that holds found calls where the list has reviewed.
func describeDrift(place elapsedRead, found, reviewed int) string {
	return fmt.Sprintf("%s %s %s: %d calls, %d reviewed", place.file, place.function, place.call, found, reviewed)
}

// describeReads lists the places of reads with their counts, sorted.
func describeReads(reads map[elapsedRead]int) []string {
	var lines []string

	for place, n := range reads {
		lines = append(lines, fmt.Sprintf("%s %q %s x%d", place.file, place.function, place.call, n))
	}

	slices.Sort(lines)

	return lines
}

func TestFlowTests_EveryElapsedTimeReadIsOnTheReviewedList(t *testing.T) {
	t.Parallel()

	found, err := elapsedReads(os.DirFS("."))
	require.NoError(t, err)

	unlisted, stale := readDrift(found, reviewedElapsedReads())

	assert.Empty(t, unlisted, "a flow test reads elapsed time: wait for an event or a count with waitOn or soon, or read a fake clock; list a lower bound, a hang bound or a fake in reviewedElapsedReads")
	assert.Empty(t, stale, "the place holds fewer reads than the list names: change or remove its entry in reviewedElapsedReads")
}

func TestReviewedElapsedReads_EachPlaceIsListedOnceWithACountAClassThatLoadCannotFailAndAReason(t *testing.T) {
	t.Parallel()

	seen := map[elapsedRead]bool{}

	for _, row := range reviewedElapsedReads() {
		assert.False(t, seen[row.place], "%v is listed twice", row.place)
		assert.Positive(t, row.count, row.place)
		assert.Contains(t, []readClass{classHang, classLower, classAbsence, classFake}, row.class, "%v: a read that load can fail is converted, not listed", row.place)
		assert.NotEmpty(t, row.reason, row.place)

		seen[row.place] = true
	}
}

func TestElapsedReads_FindsEachFormInItsFunctionAndNamesAMethodByItsType(t *testing.T) {
	t.Parallel()

	tree := fstest.MapFS{
		"a_test.go": {Data: []byte(`package flow

func TestA(t *testing.T) {
	_ = time.Since(began)
	_ = time.Until(deadline)
	_ = end.Sub(start)
	_ = end.Sub(start)
	require.Eventually(t, check, bound, tick)
	assert.Eventuallyf(t, check, bound, tick, "x")
	require.EventuallyWithT(t, collect, bound, tick)
	_ = time.Now().Before(end)
	_ = time.Now().After(end)
	_ = end.Before(time.Now())
	go func() { _ = time.Since(began) }()
}

func (s *stall) look() { _ = time.Since(began) }

func (w wait[T]) tick() { _ = time.Since(began) }

func (p pair[K, V]) tick() { _ = time.Since(began) }

func (v value) tick() { _ = time.Since(began) }

var later = func() time.Duration { return time.Since(began) }
`)},
		"b_test.go": {Data: []byte("package flow\n\nfunc TestB(t *testing.T) { _ = time.Since(began) }\n")},
	}

	got, err := elapsedReads(tree)

	require.NoError(t, err)
	assert.Equal(t, []string{
		`a_test.go "" time.Since x1`,
		`a_test.go "TestA" After x1`,
		`a_test.go "TestA" Before x2`,
		`a_test.go "TestA" Eventually x1`,
		`a_test.go "TestA" EventuallyWithT x1`,
		`a_test.go "TestA" Eventuallyf x1`,
		`a_test.go "TestA" Sub x2`,
		`a_test.go "TestA" time.Since x2`,
		`a_test.go "TestA" time.Until x1`,
		`a_test.go "pair.tick" time.Since x1`,
		`a_test.go "stall.look" time.Since x1`,
		`a_test.go "value.tick" time.Since x1`,
		`a_test.go "wait.tick" time.Since x1`,
		`b_test.go "TestB" time.Since x1`,
	}, describeReads(got))
}

func TestElapsedReads_SkipsACallThatIsNoElapsedReadAndAFileThatIsNoTestFile(t *testing.T) {
	t.Parallel()

	tree := fstest.MapFS{
		"a_test.go":          {Data: []byte("package flow\n\nfunc TestA(t *testing.T) {\n\t_ = clock.Since(began)\n\t_ = other.Until(x)\n\t_ = run()\n\t_ = funcs[0]()\n\t_ = time.Now()\n\t_ = time.After(wait)\n\t_ = a.Before(b)\n\t_ = run().After(b)\n\t_ = a.Before(run())\n\t_ = clock.Now().Before(b)\n\t_ = time.Date().After(b)\n}\n")},
		"plain.go":           {Data: []byte("package flow\n\nfunc A() { _ = time.Since(began) }\n")},
		"testdata/x_test.go": {Data: []byte("package flow\n\nfunc A() { _ = time.Since(began) }\n")},
	}

	got, err := elapsedReads(tree)

	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestElapsedReads_FailsOnATestFileThatDoesNotParse(t *testing.T) {
	t.Parallel()

	_, err := elapsedReads(fstest.MapFS{"a_test.go": {Data: []byte("package flow\nfunc (")}})

	require.ErrorContains(t, err, "parse a_test.go")
}

func TestElapsedReads_FailsOnATestFileThatCannotBeRead(t *testing.T) {
	t.Parallel()

	_, err := elapsedReads(unreadable{})

	require.ErrorContains(t, err, "read a_test.go")
}

// unreadable is a tree that lists a test file and cannot open it.
type unreadable struct{ fstest.MapFS }

func (unreadable) Glob(string) ([]string, error) { return []string{"a_test.go"}, nil }

func (unreadable) ReadFile(string) ([]byte, error) { return nil, fs.ErrPermission }

func TestReadDrift_NamesAPlaceWithMoreCallsThanTheListAllowsAndAPlaceWithFewer(t *testing.T) {
	t.Parallel()

	reviewed := []reviewedRead{
		{elapsedRead{"a_test.go", "TestA", "time.Since"}, 2, classLower, "the run starts no earlier than the window"},
		{elapsedRead{"a_test.go", "TestB", "time.Since"}, 1, classLower, "the run starts no earlier than the window"},
		{elapsedRead{"a_test.go", "TestC", "time.Since"}, 1, classLower, "the run starts no earlier than the window"},
		{elapsedRead{"a_test.go", "TestD", "time.Since"}, 1, classLower, "gone"},
	}
	found := map[elapsedRead]int{
		{"a_test.go", "TestA", "time.Since"}: 3,
		{"a_test.go", "TestB", "time.Since"}: 1,
		{"a_test.go", "TestC", "time.Since"}: 2,
		{"a_test.go", "TestE", "time.Since"}: 1,
	}

	unlisted, stale := readDrift(found, reviewed)

	assert.Equal(t, []string{
		"a_test.go TestA time.Since: 3 calls, 2 reviewed",
		"a_test.go TestC time.Since: 2 calls, 1 reviewed",
		"a_test.go TestE time.Since: 1 calls, 0 reviewed",
	}, unlisted)
	assert.Equal(t, []string{"a_test.go TestD time.Since: 0 calls, 1 reviewed"}, stale)
}
