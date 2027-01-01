package sshtest_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/sshtest"
)

func TestMachine_AnswersTheDiskScript(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	assert.Equal(t, hosttest.DFBoth, call(m, "sh", "-c", host.DiskScript, "sh", "/x").Stdout)

	m.BadDisk = true
	assert.Contains(t, call(m, "sh", "-c", host.DiskScript, "sh", "/x").Stdout, "cannot read")
}
