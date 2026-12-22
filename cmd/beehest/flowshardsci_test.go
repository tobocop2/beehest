package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

const (
	// flowPlanPercent is the share of the go test timeout that the planned time of a CI shard can take. A shard on the runner takes about
	// 10 percent more than its plan.
	flowPlanPercent = 75
	// flowShardsPerJob is the number of flow shards of one 4-core CI job.
	flowShardsPerJob = 3
)

// ciFlow is the split of the flow tests that .github/workflows/ci.yaml gives to CI.
type ciFlow struct {
	Env  map[string]string `yaml:"env"`
	Jobs struct {
		TestShards struct {
			Strategy struct {
				Matrix struct {
					Slice []string `yaml:"slice"`
				} `yaml:"matrix"`
			} `yaml:"strategy"`
		} `yaml:"test-shards"`
	} `yaml:"jobs"`
}

func readCIFlow(t *testing.T) (shards, parts int, slices []string) {
	t.Helper()

	text, err := os.ReadFile(flowRepoPath(t, ".github", "workflows", "ci.yaml"))
	require.NoError(t, err)

	var workflow ciFlow

	require.NoError(t, yaml.Unmarshal(text, &workflow))

	shards, err = strconv.Atoi(workflow.Env["FLOW_SHARD_COUNT"])
	require.NoError(t, err, "ci.yaml sets FLOW_SHARD_COUNT for all of its jobs")

	parts, err = strconv.Atoi(workflow.Env["CMD_SHARD_COUNT"])
	require.NoError(t, err, "ci.yaml sets CMD_SHARD_COUNT for all of its jobs")

	return shards, parts, workflow.Jobs.TestShards.Strategy.Matrix.Slice
}

// Each of the first jobs runs one part of the cmd/beehest tests, and each job after them runs three flow shards.
func TestCI_TheMatrixGivesEachJobOnePartOfTheCommandTestsOrThreeFlowShards(t *testing.T) {
	t.Parallel()

	shards, parts, slices := readCIFlow(t)
	require.NotEmpty(t, slices)

	want := make([]string, len(slices))
	for i := range want {
		want[i] = fmt.Sprintf("%d/%d", i+1, len(slices))
	}

	assert.Equal(t, want, slices)
	assert.Equal(t, flowShardsPerJob*(len(slices)-parts), shards)
}

// The check reads the recorded times alone, so it gives the same answer at any load of the host.
func TestCI_NoFlowShardIsPlannedNearTheGoTestTimeout(t *testing.T) {
	t.Parallel()

	shards, _, _ := readCIFlow(t)
	timeout := makeGoTestTimeout(t)

	file, err := os.Open(flowRepoPath(t, "scripts", "flow-test-times.txt"))
	require.NoError(t, err)

	defer func() { assert.NoError(t, file.Close()) }()

	var names strings.Builder

	seconds := map[string]float64{}

	for lines := bufio.NewScanner(file); lines.Scan(); {
		fields := strings.Fields(lines.Text())
		require.Len(t, fields, 2, lines.Text())

		seconds[fields[1]], err = strconv.ParseFloat(fields[0], 64)
		require.NoError(t, err)

		names.WriteString(fields[1] + "\n")
	}

	require.NotEmpty(t, seconds)

	list := putText(t, filepath.Join(t.TempDir(), "list"), names.String())
	out, err := runFlowShards(t, "assign", list, flowRepoPath(t, "scripts", "flow-test-times.txt"), strconv.Itoa(shards))
	require.NoError(t, err, out)

	planned := map[string]float64{}

	for line := range strings.Lines(out) {
		fields := strings.Fields(line)
		require.Len(t, fields, 2, line)

		planned[fields[1]] += seconds[fields[0]]
	}

	require.Len(t, planned, shards)

	limit := timeout.Seconds() * flowPlanPercent / 100

	for shard, total := range planned {
		assert.LessOrEqual(t, total, limit, "shard %s of %d: raise FLOW_SHARD_COUNT and the matrix in ci.yaml", shard, shards)
	}
}

// makeGoTestTimeout is the go test timeout that the Makefile gives each run.
func makeGoTestTimeout(t *testing.T) time.Duration {
	t.Helper()

	text, err := os.ReadFile(makefile(t))
	require.NoError(t, err)

	match := regexp.MustCompile(`(?m)^GO_TEST_TIMEOUT \?= (\S+)$`).FindSubmatch(text)
	require.NotNil(t, match, "the Makefile sets GO_TEST_TIMEOUT")

	timeout, err := time.ParseDuration(string(match[1]))
	require.NoError(t, err)

	return timeout
}

// CI sets the number of shards in the environment, and the coverage gate then wants a profile of each of them.
func TestMakefile_CoverageWantsAProfileOfEachShardThatTheEnvironmentNames(t *testing.T) {
	t.Parallel()

	out, err := flowMake(t, t.TempDir(), t.TempDir(), []string{"FLOW_SHARD_COUNT=21"}, "coverage")

	require.Error(t, err)
	assert.Contains(t, out, "coverage-flow-21.out is missing or empty")
	assert.Equal(t, 21, strings.Count(out, "is missing or empty"))
}
