package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/sshtest"
)

// sayLoad makes the fake machine answer each read of its load with the held lines.
func (g *machineGate) sayLoad(held string) {
	g.machine.Say = map[string]string{"timeout ": "beehest-load 0.4 0.3 0.2\nbeehest-cores 4\nbeehest-waiting-count 1\n" + held + "beehest-df\n" + hosttest.DFBoth}
}

func TestHeldPlace_AGateBehindACanceledJobRunsOnTheSameJobWhenThePlaceIsFree(t *testing.T) {
	t.Parallel()

	gate := newMachineGate(t)
	_, engine := stopHarness(t, gate)

	run := runInBackground2(engine, writeFlow(t, bodyFlow(stopGateBody)))
	gate.awaitPoll(t, run, 0)

	gate.machine.Mu.Lock()
	marker := stateFolderOnMachine + "/" + gate.units[0] + host.WaitingSuffix
	gate.sayLoad("beehest-held gate 1 41 beehest-old.service canceled\n")
	gate.machine.Files[marker], gate.machine.Texts[marker] = true, "- slot gate 1"
	gate.machine.Mu.Unlock()

	for range 10 {
		gate.awaitPoll(t, run, 0)
	}

	// The person stops the canceled job, so the waiting job takes the place and ends.
	gate.machine.Mu.Lock()
	gate.sayLoad("")
	gate.machine.Units[gate.units[0]].Raw = []string{sshtest.Succeeded}
	delete(gate.machine.Files, marker)
	gate.machine.Mu.Unlock()

	require.NoError(t, receive(t, run).err)
	assert.EqualValues(t, 1, gate.submits.Load(), "the run waits for the same job")
	assert.Equal(t, 1, gate.jobs())
}
