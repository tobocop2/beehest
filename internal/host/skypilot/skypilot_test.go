package skypilot

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

const (
	upCluster    = `[{"name": "lane-host", "status": "UP"}]`
	otherCluster = `[{"name": "other", "status": "UP"}]`

	prettyCluster = "[\n  {\n    \"name\": \"other\",\n    \"status\": \"UP\"\n  }\n]"
)

func TestHost_IsAHost(t *testing.T) {
	t.Parallel()

	var _ host.Host = (*Host)(nil)
}

func TestUp_PassesTheIdleMinutesTheRunLimitAndThePlacementToSkyLaunch(t *testing.T) {
	t.Parallel()

	h, sky, _ := newHost(t, hostConfig(placement()))
	sky.Plan("", "launch")

	require.NoError(t, h.Up(context.Background()))
	require.Equal(t, []string{
		"launch", "-y", "-c", "lane-host", "--down", "-i", "45",
		"--config", "gcp.managed_instance_group.run_duration=43200", "--config", noLoginWord,
		"--infra", "gcp/us-central1", "-t", "n2-standard-8",
	}, launchCall(t, sky))
}

func TestUp_ARunLimitWithAPartOfASecondGivesTheNextWholeSecond(t *testing.T) {
	t.Parallel()

	cfg := hostConfig(nil)
	cfg.MaxRun = 1900 * time.Millisecond
	h, sky, _ := newHost(t, cfg)
	sky.Plan("", "launch")

	require.NoError(t, h.Up(context.Background()))
	assert.Contains(t, launchCall(t, sky), "gcp.managed_instance_group.run_duration=2")
}

func TestUp_LeavesOutThePlacementThatTheProjectDoesNotSet(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		placed *placed
		infra  []string
	}{
		"cloud_without_region": {placed: &placed{cloud: "gcp"}, infra: []string{"--infra", "gcp"}},
		"no_placement":         {placed: nil},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, sky, _ := newHost(t, hostConfig(tt.placed))
			sky.Plan("", "launch")

			require.NoError(t, h.Up(context.Background()))
			assert.Equal(t, append([]string{
				"launch", "-y", "-c", "lane-host", "--down", "-i", "45",
				"--config", "gcp.managed_instance_group.run_duration=43200", "--config", noLoginWord,
			}, tt.infra...), launchCall(t, sky))
		})
	}
}

func TestUp_ReportsTheFailureOfSkyLaunch(t *testing.T) {
	t.Parallel()

	h, sky, _ := newHost(t, hostConfig(nil))
	sky.PlanFail("boom", "launch")

	require.ErrorIs(t, h.Up(context.Background()), link.ErrCommand)
}

func TestNew_RefusesWhatTheSkyCommandLineCannotTakeSafely(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		cluster string
		mutate  func(*model.HostConfig)
	}{
		"no_cluster":          {cluster: ""},
		"cluster_with_a_dash": {cluster: "-oProxyCommand=x"},
		"cluster_with_space":  {cluster: "a b"},
		"cloud_with_a_slash":  {cluster: "c", mutate: func(c *model.HostConfig) { c.Block = placed{cloud: "gcp/x"}.block() }},
		"instance_type_flag":  {cluster: "c", mutate: func(c *model.HostConfig) { c.Block = placed{instanceType: "--x"}.block() }},
		"region_without_cloud": {cluster: "c", mutate: func(c *model.HostConfig) {
			c.Block = placed{region: "us-central1"}.block()
		}},
		"no_idle_minutes": {cluster: "c", mutate: func(c *model.HostConfig) { c.IdleMinutes = 0 }},
		"no_run_limit":    {cluster: "c", mutate: func(c *model.HostConfig) { c.MaxRun = time.Millisecond }},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := hostConfig(placement())
			if tt.mutate != nil {
				tt.mutate(&cfg)
			}

			_, err := New(tt.cluster, cfg, nil, nil)
			require.ErrorIs(t, err, ErrConfig)
		})
	}
}

func TestStatus_RefusesAnAnswerItDoesNotRecognise(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"text_without_a_list":                 "Cluster(s) not found",
		"text_then_a_broken_list":             "Cluster(s) not found: lane-host.\n[",
		"error_text_then_an_empty_list":       "Error: could not reach the cloud API.\n[]",
		"warning_text_then_an_empty_list":     "WARNING: credentials expired\n[]",
		"other_text_after_the_not_found_line": "Cluster(s) not found: lane-host.\nError: boom\n[]",
		"two_list_lines_after_the_text":       "Cluster(s) not found: lane-host.\n[]\n" + upCluster,
		"text_then_json_null":                 "Cluster(s) not found: lane-host.\nnull",
		"json_null":                           "null",
		"json_object":                         `{"name": "lane-host", "status": "UP"}`,
		"record_without_key":                  `[{"name": "lane-host"}]`,
		"record_other_cluster_without_status": `[{"name": "other"}]`,
		"empty":                               "",
		"runtime_line_with_no_json":           mallocLine,
		"runtime_line_then_an_empty_list":     mallocLine + "\n[]",
		"empty_list_then_a_runtime_line":      "[]\n" + mallocLine,
		"list_then_a_second_list":             upCluster + "\n" + upCluster,
		"list_then_text_on_the_same_line":     upCluster + " " + mallocLine,
		"list_glued_to_text":                  upCluster + "garbage",
		"list_glued_to_a_runtime_line":        upCluster + mallocLine,
		"unnamed_record_then_a_runtime_line":  `[{"status": "UP"}]` + "\n" + mallocLine,

		"list_then_an_indented_second_list":  upCluster + "\n  " + upCluster,
		"list_then_an_indented_object":       upCluster + "\n  {\"a\": 1}",
		"list_then_an_object":                upCluster + "\n{\"a\": 1}",
		"list_then_a_cut_off_object":         upCluster + "\n{\"a\":",
		"list_then_a_cut_off_list":           upCluster + "\n[",
		"list_then_a_bracketed_warning":      upCluster + "\n[W 1215] warning",
		"a_bracketed_warning_then_a_list":    "[W 1215] warning\n" + upCluster,
		"list_then_a_blank_line_then_text":   upCluster + "\n\n" + mallocLine,
		"list_then_a_quoted_string":          upCluster + "\n\"x\"",
		"list_then_a_number":                 upCluster + "\n123",
		"list_then_null":                     upCluster + "\nnull",
		"list_then_two_runtime_lines":        upCluster + "\n" + mallocLine + "\n" + mallocLine,
		"two_runtime_lines_then_a_list":      mallocLine + "\n" + mallocLine + "\n" + upCluster,
		"runtime_line_then_an_indented_list": mallocLine + "\n  " + upCluster,
		"runtime_line_ending_in_a_return":    mallocLine + "\r\n" + upCluster,
		"list_then_a_return_and_a_line":      upCluster + "\r\n" + mallocLine,
		"pretty_list_then_a_runtime_line":    prettyCluster + "\n" + mallocLine,
		"a_runtime_line_then_a_pretty_list":  mallocLine + "\n" + prettyCluster,
		"runtime_line_then_a_bare_value":     "null\n" + upCluster,
	}

	for name, answer := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, sky, _ := newHost(t, hostConfig(nil))
			sky.Plan(answer, "status")

			_, err := h.Status(context.Background())
			require.ErrorIs(t, err, errClusterList)
		})
	}
}

const mallocLine = "python3(91181) MallocStackLogging: can't turn off malloc stack logging because it was not enabled."

func TestStatus_ReadsAListThatHasARuntimeLineBeforeOrAfterIt(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"line_before": mallocLine + "\n" + otherCluster,
		"line_after":  otherCluster + "\n" + mallocLine,
		"both":        mallocLine + "\n" + otherCluster + "\n" + mallocLine,
		"not_found_line_then_a_list_then_a_runtime_line": "Cluster(s) not found: lane-host.\n" + otherCluster + "\n" + mallocLine,
	}

	for name, answer := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, sky, _ := newHost(t, hostConfig(nil))
			sky.Plan(answer, "status")

			records, err := decodeClusters(answer)
			require.NoError(t, err)
			require.Len(t, records, 1)

			got, err := h.Status(context.Background())
			require.NoError(t, err)
			assert.Equal(t, model.HostAbsent, got.State, "the list of another cluster is read through the runtime line")
		})
	}
}

func TestStatus_ALineOnStderrBesideAnEmptyListReadsAsAbsent(t *testing.T) {
	t.Parallel()

	h, sky, _ := newHost(t, hostConfig(nil))
	sky.PlanResult(model.CommandResult{Stdout: "[]", Stderr: mallocLine}, "status")

	got, err := h.Status(context.Background())
	require.NoError(t, err)
	assert.Equal(t, model.HostAbsent, got.State)
}

func TestStatus_NamesTheStateOfAClusterThatIsNotUp(t *testing.T) {
	t.Parallel()

	for _, state := range []string{"INIT", "STOPPED"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()

			h, sky, ssh := newHost(t, hostConfig(nil))
			sky.Plan(`[{"name": "lane-host", "status": "`+state+`"}]`, "status")

			_, err := h.Status(context.Background())

			require.ErrorIs(t, err, errClusterUp)
			require.ErrorContains(t, err, state)
			assert.Empty(t, ssh.Calls, "no command runs on a cluster that is not up")
		})
	}
}

func TestStatus_AnEmptyListOrAnotherClusterMeansAbsent(t *testing.T) {
	t.Parallel()

	for _, answer := range []string{"[]", `[{"name": "other", "status": "UP"}]`} {
		h, sky, ssh := newHost(t, hostConfig(nil))
		sky.Plan(answer, "status")

		got, err := h.Status(context.Background())
		require.NoError(t, err)
		assert.Equal(t, model.HostAbsent, got.State)
		assert.Empty(t, ssh.Calls, "no command runs on a cluster that is not listed")
	}
}

func TestStatus_ReadsTheRealAnswerOfSkyPilotForAnAbsentClusterAsAbsent(t *testing.T) {
	t.Parallel()

	// The file is the stdout of `sky status -r -o json <name>` from SkyPilot 0.12.3.post1 for a cluster that does not exist.
	answer, err := os.ReadFile("testdata/status_absent_cluster.txt")
	require.NoError(t, err)

	h, sky, ssh := newHost(t, hostConfig(nil))
	sky.Plan(string(answer), "status")

	got, err := h.Status(context.Background())
	require.NoError(t, err)
	assert.Equal(t, model.HostAbsent, got.State)
	assert.Empty(t, ssh.Calls, "no command runs on a cluster that is not listed")
}

func TestStatus_ReadsAListThatFollowsTheTextOfSkyPilot(t *testing.T) {
	t.Parallel()

	h, sky, _ := newHost(t, hostConfig(nil))
	sky.Plan("Cluster(s) not found: other.\n"+`[{"name": "lane-host", "status": "INIT"}]`, "status")

	_, err := h.Status(context.Background())
	require.ErrorIs(t, err, errClusterUp, "the list after the text names the cluster, so the cluster is read and is not up")
}

func TestStatus_AcceptsThePrefixedStatusAndReadsTheDiskAndTheDrainOfTheHeadNode(t *testing.T) {
	t.Parallel()

	h, sky, ssh := newHost(t, hostConfig(nil))
	sky.Plan(`[{"name": "lane-host", "status": "ClusterStatus.UP"}]`, "status")
	ssh.PlanResult(model.CommandResult{ExitCode: 1}, "sh", ".beehest/draining")
	ssh.Plan(hosttest.DF, "df")

	got, err := h.Status(context.Background())

	require.NoError(t, err)
	assert.Equal(t, model.HostStatus{State: model.HostUp, Disk: model.DiskReading{FreeBytes: 94371840 * 1024, Readable: true}}, got)
}

func TestStatus_AMarkerOnTheHeadNodeReadsAsDraining(t *testing.T) {
	t.Parallel()

	h, sky, ssh := newHost(t, hostConfig(nil))
	sky.Plan(upCluster, "status")
	ssh.Plan("", "sh", ".beehest/draining")
	ssh.Plan(hosttest.DF, "df")

	got, err := h.Status(context.Background())

	require.NoError(t, err)
	assert.Equal(t, model.HostDraining, got.State)
}

func TestStatus_ReportsTheFailureOfSkyStatusAndOfEachReadOfTheHeadNode(t *testing.T) {
	t.Parallel()

	failing, sky, _ := newHost(t, hostConfig(nil))
	sky.PlanFail("boom", "status")

	_, err := failing.Status(context.Background())
	require.ErrorIs(t, err, link.ErrCommand)

	for name, plan := range map[string]func(ssh *proctest.Scripted){
		"the marker read drops": func(ssh *proctest.Scripted) {
			ssh.PlanResult(model.CommandResult{ExitCode: 255}, "sh", ".beehest/draining")
		},
		"the marker read fails": func(ssh *proctest.Scripted) {
			ssh.PlanResult(model.CommandResult{ExitCode: 2}, "sh", ".beehest/draining")
		},
		"the disk read fails": func(ssh *proctest.Scripted) {
			ssh.PlanResult(model.CommandResult{ExitCode: 1}, "sh", ".beehest/draining")
			ssh.PlanFail("df: boom", "df")
		},
		"the disk answer is no table": func(ssh *proctest.Scripted) {
			ssh.PlanResult(model.CommandResult{ExitCode: 1}, "sh", ".beehest/draining")
			ssh.Plan("no disk", "df")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reading, sky, ssh := newHost(t, hostConfig(nil))
			sky.Plan(upCluster, "status")
			plan(ssh)

			_, err := reading.Status(context.Background())

			require.Error(t, err)
		})
	}
}

func TestDown_RunsSkyDown(t *testing.T) {
	t.Parallel()

	h, sky, _ := newHost(t, hostConfig(nil))
	sky.Plan("", "down")

	require.NoError(t, h.Down(context.Background()))
	assert.Equal(t, [][]string{{"down", "-y", "lane-host"}}, sky.Calls)
}

// newTeardown returns a host whose head node holds nothing unbanked and whose cluster sky no longer lists after the delete.
func newTeardown(t *testing.T) (*Host, *scripts) {
	t.Helper()

	h, sky, ssh := newHost(t, hostConfig(nil))
	ssh.Plan("/home/lane\n", "pwd", "-P")
	ssh.Plan("/home/lane/repo/.git\x00", "find")
	ssh.Plan("", "for-each-ref")
	ssh.Plan("", "worktree", "list")
	ssh.PlanResult(model.CommandResult{ExitCode: 1}, "config", "--get-regexp")
	sky.Plan("", "down")
	sky.Plan(`[{"name": "other", "status": "UP"}]`, "status")

	return h, &scripts{sky: sky, ssh: ssh}
}

func TestTeardown_BanksOnTheHeadNodeThenDeletesTheCluster(t *testing.T) {
	t.Parallel()

	h, run := newTeardown(t)

	require.NoError(t, h.Teardown(t.Context()))
	assert.True(t, run.ssh.Called("lane-host", "git", "-C", "/home/lane/repo", "worktree", "list", "--porcelain"), "git runs on the head node")
	assert.Equal(t, [][]string{{"down", "-y", "lane-host"}, {"status", "-r", "-o", "json", "lane-host"}}, run.sky.Calls, "the delete is followed by a read of the status that names the cluster")
}

func TestTeardown_KeepsTheClusterWhileTheHeadNodeHoldsUnbankedWork(t *testing.T) {
	t.Parallel()

	h, run := newTeardown(t)
	run.ssh.PlanContaining("commit\t1111111111111111111111111111111111111111\t\t\trefs/heads/main\n", "%(objecttype)")

	err := h.Teardown(t.Context())

	require.ErrorIs(t, err, host.ErrUnbanked)
	assert.Empty(t, run.sky.Calls, "sky down does not run")
}

func TestRemaining_ListsTheClusterOfThisHostInAnyState(t *testing.T) {
	t.Parallel()

	h, sky, ssh := newHost(t, hostConfig(nil))
	sky.Plan(`[{"name": "other", "status": "UP"}, {"name": "lane-host-2", "status": "UP"}, {"name": "lane-host", "status": "ClusterStatus.STOPPED"}]`, "status")

	got, err := h.Remaining(t.Context())

	require.NoError(t, err)
	assert.Equal(t, []model.Remnant{{Kind: model.RemnantInstance, Name: "lane-host", State: "STOPPED"}}, got, "the cluster of this host in any state, and no cluster of another name, not even one that starts with this name")
	assert.Equal(t, [][]string{{"status", "-r", "-o", "json", "lane-host"}}, sky.Calls, "one read, with the call that Status runs")
	assert.Empty(t, ssh.Calls)
}

func TestRemaining_ListsNoBootDisk(t *testing.T) {
	t.Parallel()

	t.Run("a cluster that is up is one instance remnant and no disk", func(t *testing.T) {
		t.Parallel()

		h, sky, _ := newHost(t, hostConfig(nil))
		sky.Plan(`[{"name": "lane-host", "status": "UP", "cluster_name_on_cloud": "lane-host-1a2b", "cloud": "GCP", "region": "us-central1"}]`, "status")

		got, err := h.Remaining(t.Context())

		require.NoError(t, err)
		assert.Equal(t, []model.Remnant{{Kind: model.RemnantInstance, Name: "lane-host", State: "UP"}}, got, "the cluster record is the only remnant, whatever disk the cloud holds")
		assert.Equal(t, [][]string{{"status", "-r", "-o", "json", "lane-host"}}, sky.Calls, "no volumes, storage or cloud call is made to find a disk")
	})

	t.Run("a cluster that SkyPilot no longer lists is nothing, as a boot disk that stayed cannot be seen", func(t *testing.T) {
		t.Parallel()

		h, sky, _ := newHost(t, hostConfig(nil))
		sky.Plan(`[]`, "status")

		got, err := h.Remaining(t.Context())

		require.NoError(t, err)
		assert.Empty(t, got, "the host is reported gone: SkyPilot has no call that lists a boot disk of a gone cluster")
		assert.Equal(t, [][]string{{"status", "-r", "-o", "json", "lane-host"}}, sky.Calls, "one read only")
	})
}

func TestRemaining_AClusterThatSkyPilotDoesNotListIsNothing(t *testing.T) {
	t.Parallel()

	h, sky, _ := newHost(t, hostConfig(nil))
	sky.Plan(`[{"name": "other", "status": "UP"}]`, "status")

	got, err := h.Remaining(t.Context())

	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestRemaining_RefusesAnAnswerThatIsNotAList(t *testing.T) {
	t.Parallel()

	h, sky, _ := newHost(t, hostConfig(nil))
	sky.Plan("null", "status")

	_, err := h.Remaining(t.Context())
	require.ErrorIs(t, err, errClusterList)

	sky.PlanFail("boom", "status")

	_, err = h.Remaining(t.Context())
	require.ErrorIs(t, err, link.ErrCommand)
}
