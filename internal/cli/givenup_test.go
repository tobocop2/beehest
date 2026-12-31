package cli

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/flow"
)

func TestStatusLine_ARunThatTheEngineGaveUpSaysWhy(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	printStatus(&out, []flow.RunInfo{{ID: "item-7-r1", State: "failed", Item: "7", GivenUp: "stopped for good: why. Run beehest resume 7"}}, time.Time{})

	assert.Contains(t, out.String(), "item-7-r1\tfailed\tstopped for good: why. Run beehest resume 7\t")
}
