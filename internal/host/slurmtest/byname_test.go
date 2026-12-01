package slurmtest

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/host/hosttest"
)

func TestCluster_ListsTheJobsOfANameAndMarksTheCanceledOnes(t *testing.T) {
	t.Parallel()

	c := up(hosttest.Working)
	call(c, "sbatch", "--parsable", "--job-name=gate-a", "--wrap=x")
	call(c, "sbatch", "--parsable", "--job-name=gate-b", "--wrap=x")

	assert.Equal(t, "42|RUNNING\n", call(c, "squeue", "-h", "--name=gate-a", "-o", "%i|%T").Stdout)
	assert.Equal(t, "\n", call(c, "squeue", "-h", "--name=none", "-o", "%i|%T").Stdout)

	c.Jobs["42"].Forgot = true
	assert.Equal(t, "\n", call(c, "squeue", "-h", "--name=gate-a", "-o", "%i|%T").Stdout, "the controller forgot the job")
	assert.Equal(t, "42|RUNNING\n", call(c, "sacct", "-X", "-n", "-P", "-S", "now-7days", "--name=gate-a", "-o", "JobID,State").Stdout)

	c.Jobs["42"].Canceled = true
	assert.Contains(t, call(c, "sacct", "--name=gate-a", "-o", "JobID,State").Stdout, "42|CANCELLED") //nolint:misspell // Slurm's spelling

	c.Jobs["42"].Vanished = true
	assert.Equal(t, "\n", call(c, "sacct", "--name=gate-a", "-o", "JobID,State").Stdout)

	c.BadLookup = "squeue"
	assert.Equal(t, 1, call(c, "squeue", "--name=gate-a", "-o", "%i|%T").ExitCode)
}

func TestCluster_ListsTheJobsOfOneNameInTheOrderOfTheirIds(t *testing.T) {
	t.Parallel()

	c := up(hosttest.Working)

	var rows strings.Builder

	for range 9 {
		rows.WriteString(submit(c, hosttest.PassingCommand) + "|RUNNING\n")
	}

	want := rows.String()

	for range 5 {
		assert.Equal(t, want, call(c, "squeue", "-h", "--name=g", "-o", "%i|%T").Stdout)
		assert.Equal(t, want, call(c, "sacct", "-X", "-n", "-P", "--name=g", "-o", "JobID,State").Stdout)
	}
}

func TestCluster_ListsTheJobsInTheOrderOfTheIdNumbersNotOfTheText(t *testing.T) {
	t.Parallel()

	c := up(hosttest.Working)
	c.Next = 97

	var rows strings.Builder

	for range 4 {
		rows.WriteString(submit(c, hosttest.PassingCommand) + "|RUNNING\n")
	}

	assert.Equal(t, "98|RUNNING\n99|RUNNING\n100|RUNNING\n101|RUNNING\n", rows.String())
	assert.Equal(t, rows.String(), call(c, "squeue", "-h", "--name=g", "-o", "%i|%T").Stdout)
	assert.Equal(t, rows.String(), call(c, "sacct", "-X", "-n", "-P", "--name=g", "-o", "JobID,State").Stdout)
}
