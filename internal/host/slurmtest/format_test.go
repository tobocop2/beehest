package slurmtest

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/host/hosttest"
)

func TestCluster_AnswersInTheOrderOfTheFormatItGets(t *testing.T) {
	t.Parallel()

	c := up(hosttest.Working)
	id := submit(c, hosttest.PassingCommand)
	byName := func(command, format string) string {
		return call(c, command, "--name=g", "-o", format).Stdout
	}

	assert.Equal(t, id+"|RUNNING\n", byName("squeue", "%i|%T"))
	assert.Equal(t, "RUNNING|"+id+"\n", byName("squeue", "%T|%i"))
	assert.Equal(t, id+"|RUNNING\n", byName("sacct", "JobID,State"))
	assert.Equal(t, "RUNNING|"+id+"\n", byName("sacct", "State,JobID"))
	assert.Equal(t, "0:0|RUNNING|"+id+"\n", byName("sacct", "ExitCode,State,JobID"))
	assert.Equal(t, "RUNNING\n", call(c, "squeue", "-h", "-j", id, "-o", "%T").Stdout)
	assert.Equal(t, id+"|RUNNING\n", byName("squeue", "'%i|%T'"), "the adapter puts single quotes around a format with a shell character")
}

func TestCluster_AReadByIdPrintsTheColumnsInTheOrderOfTheList(t *testing.T) {
	t.Parallel()

	c := up(hosttest.Working)
	passing := submit(c, hosttest.PassingCommand)
	failing := submit(c, hosttest.FailingCommand)
	read := func(id, format string) string {
		return call(c, "sacct", "-X", "-n", "-P", "-j", id, "-o", format).Stdout
	}

	assert.Equal(t, "COMPLETED|0:0\n", read(passing, "State,ExitCode"))
	assert.Equal(t, "0:0|COMPLETED\n", read(passing, "ExitCode,State"))
	assert.Equal(t, "FAILED|1:0\n", read(failing, "State,ExitCode"))
}

func TestCluster_RefusesAFormatWithAFieldItDoesNotKnow(t *testing.T) {
	t.Parallel()

	c := up(hosttest.Working)
	id := submit(c, hosttest.PassingCommand)

	for name, words := range map[string][]string{
		"squeue_short_state_by_name": {"squeue", "-h", "--name=g", "-o", "%i|%t"},
		"squeue_short_state_by_id":   {"squeue", "-h", "-j", id, "-o", "%t"},
		"squeue_no_format":           {"squeue", "-h", "-j", id},
		"squeue_flag_without_value":  {"squeue", "-h", "-j", id, "-o"},
		"sacct_unknown_column":       {"sacct", "-X", "-n", "-P", "--name=g", "-o", "JobID,Elapsed"},
		"sacct_lower_case_column":    {"sacct", "-X", "-n", "-P", "-j", id, "-o", "state"},
		"sacct_no_format":            {"sacct", "-X", "-n", "-P", "-j", id},
	} {
		got := call(c, words...)

		assert.Equal(t, 1, got.ExitCode, name)
		assert.Empty(t, got.Stdout, name)
		assert.NotEmpty(t, got.Stderr, name)
	}
}
