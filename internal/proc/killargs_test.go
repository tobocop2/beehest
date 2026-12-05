package proc_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/proc"
)

func TestKillArgs_SendSIGKILLToEveryProcessOfTheUnit(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"--user", "kill", "--kill-whom=all", "--signal=SIGKILL", "beehest-x"}, proc.KillArgs("beehest-x"))
}
