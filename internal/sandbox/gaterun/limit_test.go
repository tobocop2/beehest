package gaterun

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

const droppedMark = "[the start of the output is dropped: it is longer than the limit]\n"

func TestSandbox_ACommandCallWhoseOutputIsTooLongHasTheCodeThatSaysSo(t *testing.T) {
	t.Parallel()

	long := &recorder{prints: strings.Repeat("x", model.OutputLimit)}

	_, code := boxOver(t, long).Asked("p", &model.Sandbox{}).Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)
	assert.Equal(t, model.ExitOutputTooLong, code)

	out, code := boxOver(t, long).Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)
	assert.Equal(t, 0, code, "the code of a gate is its verdict")
	assert.Contains(t, out, droppedMark)
	assert.Less(t, len(out), model.OutputLimit+4096)

	_, code = boxOver(t, &recorder{}).Asked("p", &model.Sandbox{}).Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)
	assert.Equal(t, 0, code)
}

func TestSandbox_TheProjectGateHoldsTheEndOfTheOutputOfAStepAndNoMore(t *testing.T) {
	t.Parallel()

	long := &recorder{prints: strings.Repeat("x ", 2*model.ReportLimit)}

	step, code := boxOver(t, long).RunGate(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)
	assert.Equal(t, 0, code)

	job, code := boxOver(t, long).RunJob(t.Context(), "p", t.TempDir(), t.TempDir(), []string{"true"}, nil, 0)
	assert.Equal(t, 0, code)

	for _, out := range []string{step, job} {
		assert.Contains(t, out, droppedMark)
		assert.Contains(t, out, "x ran\n")
		assert.Less(t, len(out), 2*model.ReportLimit)
	}
}

func TestSandbox_ACanceledCommandCallWithALongOutputDoesNotReportTheLimit(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	canceled := &recorder{prints: strings.Repeat("x", model.OutputLimit), code: 130, during: func(string) { cancel() }}

	_, code := boxOver(t, canceled).Asked("p", &model.Sandbox{}).Run(ctx, "p", t.TempDir(), []string{"true"}, nil, 0)

	assert.Equal(t, 130, code)
}

func TestSandbox_ACommandCallThatReachesItsTimeLimitAndTheSizeLimitHasTheCodeThatSaysBoth(t *testing.T) {
	t.Parallel()

	slow := &recorder{prints: strings.Repeat("x", model.OutputLimit), during: func(string) { time.Sleep(2 * time.Second) }}

	_, code := boxOver(t, slow).Asked("p", &model.Sandbox{}).Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, time.Second)

	assert.Equal(t, model.ExitTooLongAtTimeLimit, code)
}
