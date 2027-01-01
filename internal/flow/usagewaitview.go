package flow

import (
	"strings"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/model"
)

// usageWaitLine is the name that the step view gives to the wait for the login of the run, in place of the name of the sleep.
const usageWaitLine = "usage_wait"

// usageWaitOf reads what the sleep of a run waits for, when the last records are a choice with no runner and then the sleep.
func usageWaitOf(records []dbos.StepInfo) *model.UsageWait {
	last := len(records) - 1
	if last < 1 || records[last].StepName != sleepStep {
		return nil
	}

	before := records[last-1]
	if !isLoginStep(before) && !strings.HasSuffix(before.StepName, usageWaitSub) {
		return nil
	}

	var wait *model.UsageWait

	decodeThen(before.Output, func(choice loginChoice) { wait = choice.Wait })

	return wait
}
