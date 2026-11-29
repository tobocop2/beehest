package remediation_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCheck_AcceptsTheShippedWorkflowsOnThePathRules(t *testing.T) {
	t.Parallel()

	found, _ := moduleChecker(t).Check("workflow.star")

	problems := make([]string, len(found))
	for i, d := range found {
		problems[i] = fmt.Sprintf("%d:%d %s", d.Line, d.Col, d.Text)
	}

	assert.Empty(t, problems)
}
