package forgetest

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFixture_ApproverIsTheAuthorUnlessTheFixtureNamesOne(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "ann", Fixture{Author: "ann"}.approver())
	assert.Equal(t, "bea", Fixture{Author: "ann", Approver: "bea"}.approver())
}
