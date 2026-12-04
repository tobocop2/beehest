package gate

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

func TestStepsKey_AListWithNoTimeoutKeepsTheExactTextItHadBeforeStepsHadTimeouts(t *testing.T) {
	t.Parallel()

	steps := []model.GateSpec{{Name: "a", Command: "make"}, {Name: "b", Command: "make b"}}

	assert.Equal(t, `[{"a" "make"} {"b" "make b"}]`, stepsKey(steps))
	assert.Equal(t, "[]", stepsKey(nil))
}

func TestStepsKey_AStepWithATimeoutAddsItToTheText(t *testing.T) {
	t.Parallel()

	steps := []model.GateSpec{{Name: "a", Command: "make", Timeout: 90 * time.Second}, {Name: "b", Command: "make b"}}

	assert.Equal(t, `[{"a" "make" "1m30s"} {"b" "make b"}]`, stepsKey(steps))
}

func TestStepsKey_AStepWithAReportAddsItsTimeoutAndItsGlobAndTwoReportsGiveTwoTexts(t *testing.T) {
	t.Parallel()

	withReport := []model.GateSpec{{Name: "a", Command: "make", Report: "reports/*.xml"}, {Name: "b", Command: "make b"}}
	other := []model.GateSpec{{Name: "a", Command: "make", Report: "out/*.xml"}, {Name: "b", Command: "make b"}}
	timed := []model.GateSpec{{Name: "a", Command: "make", Timeout: 90 * time.Second, Report: "reports/*.xml"}}

	assert.Equal(t, `[{"a" "make" "0s" "reports/*.xml"} {"b" "make b"}]`, stepsKey(withReport))
	assert.Equal(t, `[{"a" "make" "1m30s" "reports/*.xml"}]`, stepsKey(timed))
	assert.NotEqual(t, stepsKey(withReport), stepsKey(other))
}
