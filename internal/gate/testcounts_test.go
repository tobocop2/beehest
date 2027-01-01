package gate

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// threeCases writes a report of three test cases, one of them skipped, to the file.
func threeCases(file string) string {
	return "mkdir -p r && printf '<testsuites><testsuite><testcase name=\"a\"/><testcase\\nname=\"b\"></testcase><testcase name=\"c\"><skipped/></testcase></testsuite></testsuites>' > " + file
}

func TestCounts_AHostJobCarriesTheCountsOfEachStepInItsMarkerLine(t *testing.T) {
	t.Parallel()

	repo, head, tip := stepsRepo(t)
	project := stepList(
		model.GateSpec{Name: "unit", Command: threeCases("r/unit.xml"), Report: "r/unit.xml"},
		model.GateSpec{Name: "red", Command: threeCases("r/red.xml") + "; exit 3", Report: "r/red.xml"},
		model.GateSpec{Name: "lint", Command: "echo ok"},
		model.GateSpec{Name: "again", Command: threeCases("r/more.xml"), Report: "r/*.xml"},
		model.GateSpec{Name: "none", Command: "echo ok", Report: "absent/*.xml"},
	)

	log := stepsJob(t, project, repo, head, "main", tip)
	steps := stepMarkerResults(log[max(0, len(log)-logTailSize):], project)

	require.Len(t, steps, 5)
	assert.Equal(t, &TestCount{Ran: 2, Skipped: 1}, steps[0].Tests, log)
	assert.Equal(t, &TestCount{Ran: 2, Skipped: 1}, steps[1].Tests, "a step that fails names the tests of the report that it wrote")
	assert.Equal(t, []Status{StatusPass, StatusFail}, []Status{steps[0].Status, steps[1].Status})
	assert.Equal(t, []int{0, 3}, []int{steps[0].RC, steps[1].RC})
	assert.Nil(t, steps[2].Tests, "a step with no report has no count")
	assert.Nil(t, steps[3].Tests, "the files of the glob held the cases of earlier steps, so a count would hold them too")
	assert.Nil(t, steps[4].Tests)
}

func TestCounts_AMarkerLineWithACountThatIsNoNumberReadsAsAFailure(t *testing.T) {
	t.Parallel()

	project := stepList(model.GateSpec{Name: "unit", Command: "true", Report: "r/*.xml"})
	steps := stepMarkerResults(stepMarker+" unit rc=0 tests=many skipped=0\n", project)

	require.Len(t, steps, 1)
	assert.Equal(t, StatusFail, steps[0].Status)
	assert.Nil(t, steps[0].Tests)
}

func TestCounts_OfNoTestCaseThereIsNoCount(t *testing.T) {
	t.Parallel()

	assert.Nil(t, testCount(0, 0))
	assert.Equal(t, &TestCount{Ran: 0, Skipped: 2}, testCount(2, 5))
}

// locatingRemote is a host that knows the path of the log of a job, and reads it.
type locatingRemote struct {
	Remote

	log, path       string
	logErr, pathErr error
}

func (r locatingRemote) Log(context.Context, model.JobID) (string, error) { return r.log, r.logErr }

func (r locatingRemote) LogPath(context.Context, model.JobID) (string, error) {
	return r.path, r.pathErr
}

type succeeded struct{ Remote }

func (succeeded) Wait(context.Context, model.JobID) (model.JobState, error) {
	return model.JobSucceeded, nil
}

func TestCounts_AGreenHostGateNamesTheHostTheLogAndTheCounts(t *testing.T) {
	t.Parallel()

	project := stepList(model.GateSpec{Name: "unit", Command: "true", Report: "r/*.xml"})
	project.BuildHost = "cluster"
	marked := stepMarker + " unit rc=0 tests=3 skipped=1\n"

	for name, test := range map[string]struct {
		host  Remote
		log   string
		tests *TestCount
	}{
		"all_read":    {host: locatingRemote{Remote: succeeded{}, log: marked, path: "/work/.beehest/7.log"}, log: "/work/.beehest/7.log", tests: &TestCount{Ran: 2, Skipped: 1}},
		"log_unread":  {host: locatingRemote{Remote: succeeded{}, logErr: assert.AnError, path: "/work/.beehest/7.log", pathErr: assert.AnError}},
		"no_log_read": {host: succeeded{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result, err := wait(t.Context(), test.host, project, "7", "abc")

			require.NoError(t, err)
			assert.True(t, result.Passed)
			assert.Equal(t, "cluster", result.Host)
			assert.Equal(t, test.log, result.Log)
			require.Len(t, result.Steps, 1)
			assert.Equal(t, test.tests, result.Steps[0].Tests)
			assert.Empty(t, result.Report, "the log holds no output, or the host cannot give it")
			assert.Empty(t, result.Steps[0].Output)
		})
	}
}

func TestCounts_AProjectWithAReportKeepsRoomForTheCountsInEachMarkerLine(t *testing.T) {
	t.Parallel()

	plain := stepList(model.GateSpec{Name: "unit", Command: "true"})
	counted := stepList(model.GateSpec{Name: "unit", Command: "true", Report: "r/*.xml"})

	assert.Equal(t, OutputLimit(1), hostLimit(plain))
	assert.Equal(t, OutputLimit(1)-len(" tests=9999999 skipped=9999999"), hostLimit(counted))
}
