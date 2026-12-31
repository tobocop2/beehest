package main

import (
	"testing"

	"github.com/rogpeppe/go-internal/testscript"
)

func TestE2EWaits_TheGuardOfAWaitForStepsStaysAWindowWithNoStep(t *testing.T) {
	t.Parallel()

	testscript.Run(t, waitProbe(t, func(ts *testscript.TestScript) {
		w := e2eStepWait(ts, ts.MkAbs("log"), "done")
		if w.bound != e2eWait || w.steps == nil {
			ts.Fatalf("a window of the wait for steps is %s", w.bound)
		}
	}))
}

func TestE2EWaits_AWaitForStepsEndsWithTheOtherWaitsOfTheScript(t *testing.T) {
	t.Parallel()

	testscript.Run(t, waitProbe(t, func(ts *testscript.TestScript) {
		if _, limited := t.Deadline(); !limited {
			return
		}

		w := e2eStepWait(ts, ts.MkAbs("log"), "done")
		if w.end.IsZero() || !w.end.Equal(e2eEnd(ts)) {
			ts.Fatalf("the wait for steps ends at %s, and the script gives up at %s", w.end, e2eEnd(ts))
		}
	}))
}
