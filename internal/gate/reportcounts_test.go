package gate_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/gate"
)

func TestReport_ALocalGateCountsTheTestsThatRanAndThatItSkipped(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		report string
		code   int
		want   *gate.TestCount
	}{
		"skipped_elements":   {report: `<testsuite><testcase/><testcase><skipped/></testcase></testsuite>`, want: &gate.TestCount{Ran: 1, Skipped: 1}},
		"skipped_attribute":  {report: `<testsuite tests="12" skipped="2"/>`, want: &gate.TestCount{Ran: 10, Skipped: 2}},
		"one_skip_of_three":  {report: `<testsuite><testcase/><testcase/><testcase><skipped/></testcase></testsuite>`, want: &gate.TestCount{Ran: 2, Skipped: 1}},
		"nested_suites":      {report: `<testsuite tests="5" skipped="1"><testsuite tests="4" skipped="2"/></testsuite>`, want: &gate.TestCount{Ran: 6, Skipped: 3}},
		"suites":             {report: `<testsuites><testsuite tests="3" skipped="1"/><testsuite tests="4" skipped="1"/></testsuites>`, want: &gate.TestCount{Ran: 5, Skipped: 2}},
		"a_red_step":         {report: `<testsuite tests="2"/>`, code: 1, want: &gate.TestCount{Ran: 2}},
		"no_tests":           {report: `<testsuite tests="0"/>`},
		"a_report_not_valid": {report: `<testsuite`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result, err := runWithReports(t, test.code, "r/*.xml", map[string]string{"r/a.xml": test.report})

			require.NoError(t, err)
			require.Len(t, result.Steps, 1)
			assert.Equal(t, test.want, result.Steps[0].Tests)
			assert.Empty(t, result.Host, "a gate on this machine keeps no log file")
			assert.Empty(t, result.Log)
		})
	}
}
