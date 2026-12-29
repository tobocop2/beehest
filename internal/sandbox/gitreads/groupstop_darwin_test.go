package gitreads

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestDeveloperFolder_AHangupOfTheGroupDoesNotEndXcodeSelect(t *testing.T) { //nolint:paralleltest // the copy sets PATH
	underAGroupStop(t, "xcode-select", "echo /usr", func(t *testing.T, program string) {
		t.Setenv("PATH", filepath.Dir(program)+":/usr/bin:/bin")

		assert.Equal(t, "/usr", developerFolderWithin(nil, time.Minute))
	})
}
