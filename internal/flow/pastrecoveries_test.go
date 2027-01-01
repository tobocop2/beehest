package flow

import (
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
)

func TestGivenUp_OnlyARunPastTheRecoveriesOfTheLibraryCountsAsStartedTooOften(t *testing.T) {
	t.Parallel()

	assert.False(t, run{Status: dbos.WorkflowStatus{Attempts: maxRecoveries + 1}}.pastRecoveries())
	assert.True(t, run{Status: dbos.WorkflowStatus{Attempts: maxRecoveries + 2}}.pastRecoveries())
}
