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
	assert.Equal(t, "g\n", byName("squeue", "%j"))
	assert.Equal(t, "g\n", byName("sacct", "JobName"))
	assert.Equal(t, id+"|RUNNING\n", byName("sacct", "JobID,State"))
	assert.Equal(t, "RUNNING|"+id+"\n", byName("sacct", "State,JobID"))
	assert.Equal(t, "0:0|RUNNING|"+id+"\n", byName("sacct", "ExitCode,State,JobID"))
	assert.Equal(t, "RUNNING\n", call(c, "squeue", "-h", "-j", id, "-o", "%T").Stdout)
	assert.Equal(t, id+"|RUNNING\n", byName("squeue", "'%i|%T'"), "the adapter puts single quotes around a format with a shell character")
	assert.Equal(t, "'"+id+"|RUNNING\n", byName("squeue", "'%i|%T"), "a quote at one end of a word is not a pair of quotes")
	assert.Equal(t, "'\n", byName("squeue", "'"), "one quote is not a pair of quotes")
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
		"sacct_unknown_with_width":   {"sacct", "-X", "-n", "-P", "-j", id, "-o", "Elapsed%20"},
		"sacct_name_longer_than_all": {"sacct", "-X", "-n", "-P", "-j", id, "-o", "ExitCodeX"},
		"sacct_width_without_name":   {"sacct", "-X", "-n", "-P", "-j", id, "-o", "%5"},
		"sacct_flag_without_value":   {"sacct", "-X", "-n", "-P", "-j", id, "-o"},
		"sacct_no_format":            {"sacct", "-X", "-n", "-P", "-j", id},
	} {
		got := call(c, words...)

		assert.Equal(t, 1, got.ExitCode, name)
		assert.Empty(t, got.Stdout, name)
		assert.NotEmpty(t, got.Stderr, name)
	}
}

func TestCluster_AcceptsEveryFormOfAColumnListThatSacctAccepts(t *testing.T) {
	t.Parallel()

	c := up(hosttest.Working)
	id := submit(c, hosttest.PassingCommand)

	for name, words := range map[string][]string{
		"lower_case_columns": {"sacct", "-X", "-n", "-P", "-j", id, "-o", "jobid,state"},
		"mixed_case_columns": {"sacct", "-X", "-n", "-P", "-j", id, "-o", "jObId,sTaTe"},
		"width_suffix":       {"sacct", "-X", "-n", "-P", "-j", id, "-o", "JobID%20,State%5"},
		"left_width_suffix":  {"sacct", "-X", "-n", "-P", "-j", id, "-o", "JobID%-20,State%-5"},
		"joined_short_flag":  {"sacct", "-X", "-n", "-P", "-j", id, "-ojobid,state"},
		"long_flag_equals":   {"sacct", "-X", "-n", "-P", "-j", id, "--format=jobid,state"},
		"long_flag_word":     {"sacct", "-X", "-n", "-P", "-j", id, "--format", "jobid,state"},
		"joined_job_id":      {"sacct", "-X", "-n", "-P", "-j" + id, "-o", "JobID,State"},
		"long_job_id":        {"sacct", "-X", "-n", "-P", "--jobs", id, "-o", "JobID,State"},
		"quoted_joined_flag": {"sacct", "-X", "-n", "-P", "-j", id, "'-ojobid,state'"},
		"quoted_long_flag":   {"sacct", "-X", "-n", "-P", "-j", id, "'--format=jobid,state'"},
		"quoted_word_value":  {"sacct", "-X", "-n", "-P", "-j", id, "-o", "'jobid,state'"},
		"prefix_names":       {"sacct", "-X", "-n", "-P", "-j", id, "-o", "Job,Stat"},
		"trailing_comma":     {"sacct", "-X", "-n", "-P", "-j", id, "-o", "JobID,State,"},
		"width_not_a_number": {"sacct", "-X", "-n", "-P", "-j", id, "-o", "JobID,State%wide"},
	} {
		got := call(c, words...)

		assert.Equal(t, 0, got.ExitCode, name)
		assert.Equal(t, id+"|COMPLETED\n", got.Stdout, name)
	}

	byName := call(c, "sacct", "-X", "-n", "-P", "--name=g", "-ojobid%8,state")

	assert.Equal(t, 0, byName.ExitCode)
	assert.Equal(t, id+"|RUNNING\n", byName.Stdout, "a read by name lists the job as the queue holds it")
}

func TestCluster_AcceptsEveryFormOfASqueueFormatThatSqueueAccepts(t *testing.T) {
	t.Parallel()

	c := up(hosttest.Working)
	id := submit(c, hosttest.PassingCommand)
	c.Jobs[id].Live = 10 // every read by id below finds the job in the queue

	for name, words := range map[string][]string{
		"joined_short_flag":  {"squeue", "-h", "-j", id, "-o%i|%T"},
		"long_flag_equals":   {"squeue", "-h", "-j", id, "--format=%i|%T"},
		"long_flag_word":     {"squeue", "-h", "-j", id, "--format", "%i|%T"},
		"joined_job_id":      {"squeue", "-h", "-j" + id, "-o", "%i|%T"},
		"long_job_id":        {"squeue", "-h", "--jobs=" + id, "-o", "%i|%T"},
		"by_name_joined":     {"squeue", "-h", "--name=g", "-o%i|%T"},
		"quoted_joined_flag": {"squeue", "-h", "-j", id, "'-o%i|%T'"},
		"quoted_long_flag":   {"squeue", "-h", "-j", id, "'--format=%i|%T'"},
	} {
		got := call(c, words...)

		assert.Equal(t, 0, got.ExitCode, name)
		assert.Equal(t, id+"|RUNNING\n", got.Stdout, name)
	}
}

func TestCluster_RefusesAReadWithNoJobToRead(t *testing.T) {
	t.Parallel()

	c := up(hosttest.Working)
	submit(c, hosttest.PassingCommand)

	for name, words := range map[string][]string{
		"squeue_no_job_id":      {"squeue", "-h", "-o", "%T"},
		"sacct_no_job_id":       {"sacct", "-X", "-n", "-P", "-o", "State"},
		"squeue_unknown_job_id": {"squeue", "-h", "-j", "999", "-o", "%T"},
	} {
		got := call(c, words...)

		assert.Equal(t, 1, got.ExitCode, name)
		assert.Empty(t, got.Stdout, name)
		assert.Contains(t, got.Stderr, "no job to read", name)
	}
}

func TestCluster_ASacctReadOfAnIdNoJobHasPrintsNothingAndSucceeds(t *testing.T) {
	t.Parallel()

	c := up(hosttest.Working)
	submit(c, hosttest.PassingCommand)

	got := call(c, "sacct", "-X", "-n", "-P", "-j", "999", "-o", "State")

	assert.Equal(t, 0, got.ExitCode)
	assert.Empty(t, got.Stdout)
	assert.Empty(t, got.Stderr)
}

func TestRow_RendersAColumnListWithWhiteSpaceAfterACommaAsSacctReadsIt(t *testing.T) {
	t.Parallel()

	got, known := (&Job{}).row("42", "COMPLETED").render("sacct", "JobID, \tState, ExitCode")

	assert.True(t, known)
	assert.Equal(t, "42|COMPLETED|0:0", got)
}
