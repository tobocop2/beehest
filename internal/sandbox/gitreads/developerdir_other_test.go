//go:build !darwin

package gitreads

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDeveloperFolder_IsEmptyOnASystemWithNoDeveloperFolderOfApple(t *testing.T) {
	t.Parallel()

	assert.Empty(t, DeveloperFolder([]string{"DEVELOPER_DIR=/d"}))
}
