package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gatepkg "github.com/tobocop2/beehest/internal/gate"
)

const gateRecordFlow = `def main(item):
    check = gate(name = "g")
    if hasattr(check, "log") or hasattr(check, "build_host"):
        fail("the workflow reads where the log is")
    if hasattr(check, "step_tests") or "tests" in check.steps[0]:
        fail("the workflow reads the test counts")
`

func TestStatus_AGreenGateOfABuildHostNamesItsStepsCountsHostAndLog(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.gate.results = []GateResult{{
		Passed: true, Head: "abc1234", Host: "cluster", Log: "/work/.beehest/7.log",
		Steps: []GateStep{{Name: "unit", Status: passStatus, Tests: &gatepkg.TestCount{Ran: 12, Skipped: 1}}},
	}}
	harness.flowIs(t, gateRecordFlow)

	_, err := harness.engine(t).Run(testItem, testProject)
	require.NoError(t, err)

	info := onlyRun(t, harness.client(t, testVersion))

	require.NotNil(t, info.Gate)
	assert.Contains(t, info.Notes(), "gate pass at abc1234: unit pass (12 ran, 1 skipped), host cluster, log /work/.beehest/7.log")
}
