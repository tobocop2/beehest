package cli

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/flow"
)

func TestStatusLine_ARunThatWaitsForAnAgentNamesItsProcess(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	printStatus(&out, []flow.RunInfo{
		{ID: "item-7-r1", State: "canceled", Item: "7", Held: &flow.HeldAgent{Process: 41}},
		{ID: "item-8-r1", State: "running", Item: "8", Held: &flow.HeldAgent{Process: 42, Unproved: true}},
	}, time.Time{})

	assert.Contains(t, out.String(), "\tholds its item until its agent ends (process 41)\titem 7\n")
	assert.Contains(t, out.String(), "\tholds its item until process 42 ends, which can be its agent\titem 8\n")
}

func TestStatusLine_ARunThatTheEngineGaveUpSaysWhy(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	printStatus(&out, []flow.RunInfo{{ID: "item-7-r1", State: "failed", Item: "7", GivenUp: "stopped for good: why. Run beehest resume 7"}}, time.Time{})

	assert.Contains(t, out.String(), "item-7-r1\tfailed\tstopped for good: why. Run beehest resume 7\t")
}
