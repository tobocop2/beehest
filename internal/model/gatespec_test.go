package model_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

func TestGateSpec_TimeoutSecondsRoundsAPartOfASecondUp(t *testing.T) {
	t.Parallel()

	assert.EqualValues(t, 2, model.GateSpec{Timeout: 1500 * time.Millisecond}.TimeoutSeconds())
	assert.EqualValues(t, 3, model.GateSpec{Timeout: 3 * time.Second}.TimeoutSeconds())
}

func TestProject_ReportGlobsAreTheReportsOfTheStepsOfAListOrTheTestReportOfAString(t *testing.T) {
	t.Parallel()

	list := model.Project{GateSteps: []model.GateSpec{{Name: "a", Report: "a/*.xml"}, {Name: "b"}, {Name: "c", Report: "c/*.xml"}}, TestReport: "ignored.xml"}

	assert.Equal(t, []string{"a/*.xml", "c/*.xml"}, list.ReportGlobs())
	assert.Equal(t, []string{"r.xml"}, model.Project{Gate: "make", TestReport: "r.xml"}.ReportGlobs())
	assert.Empty(t, model.Project{Gate: "make"}.ReportGlobs())
}
