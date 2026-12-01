package model_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

func TestStartAt_StartsARelativePathAtTheFolderAndKeepsAnAbsolutePath(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "/work/tools/hooks", model.StartAt("tools/hooks", "/work"))
	assert.Equal(t, "/opt/hooks", model.StartAt("/opt/hooks", "/work"))
}

func TestExpandHome_ReplacesALeadingTildeAndLeavesEveryOtherPath(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "/home/o", model.ExpandHome("~", "/home/o"))
	assert.Equal(t, "/home/o/shared", model.ExpandHome("~/shared", "/home/o"))
	assert.Equal(t, "~other/shared", model.ExpandHome("~other/shared", "/home/o"), "only ~ and ~/ stand for the home folder")
	assert.Equal(t, "/opt/hooks", model.ExpandHome("/opt/hooks", "/home/o"))
	assert.Equal(t, "tools/~/hooks", model.ExpandHome("tools/~/hooks", "/home/o"))
}
