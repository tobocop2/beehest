package testfile_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/planted/testfile"
)

func TestIsTest_ReportsWhetherTheFileHoldsTests(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]bool{"fix_test.go": true, "internal/gate/run_test.go": true, "main.go": false, "README.md": false} {
		assert.Equal(t, want, testfile.IsTest(name), name)
	}
}

func TestCount_CountsTheFilesThatHoldTests(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 1, testfile.Count([]string{"fix_test.go", "main.go"}))
}
