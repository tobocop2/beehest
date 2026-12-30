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
