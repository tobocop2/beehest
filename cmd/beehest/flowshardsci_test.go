package main

import (
	"bufio"
	"encoding/json"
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
	Jobs map[string]struct {
		Env      map[string]string `yaml:"env"`
		Needs    any               `yaml:"needs"`
		Outputs  map[string]string `yaml:"outputs"`
		Strategy struct {
			Matrix struct {
				Slice any `yaml:"slice"`
			} `yaml:"matrix"`
		} `yaml:"strategy"`
	} `yaml:"jobs"`
}

func readCIWorkflow(t *testing.T) ciFlow {
	t.Helper()

	var workflow ciFlow

	require.NoError(t, yaml.Unmarshal([]byte(mustReadFlow(t, flowRepoPath(t, ".github", "workflows", "ci.yaml"))), &workflow))

	return workflow
}

// readCIFlow gives the split of CI: the plan job prints the number of flow shards and the matrix with the same command as this.
func readCIFlow(t *testing.T) (shards, parts int, slices []string) {
	t.Helper()

	parts, err := strconv.Atoi(readCIWorkflow(t).Env["CMD_SHARD_COUNT"])
	require.NoError(t, err, "ci.yaml sets CMD_SHARD_COUNT for all of its jobs")

	out, err := runFlowShards(t, "ci", flowRepoPath(t, "scripts", "flow-test-times.txt"), makeGoTestTimeout(t).String(), strconv.Itoa(parts))
	require.NoError(t, err, out)

	shards, slices = parsePlan(t, out)

	return shards, parts, slices
}

// parsePlan reads the two lines of "flow-shards.sh ci".
func parsePlan(t *testing.T, out string) (shards int, slices []string) {
	t.Helper()

	count, list, found := strings.Cut(strings.TrimSpace(out), "\n")
	require.True(t, found, out)

	shards, err := strconv.Atoi(strings.TrimPrefix(count, "shards="))
	require.NoError(t, err, out)
	require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(list, "slices=")), &slices), out)

	return shards, slices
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

// The jobs of ci.yaml take the number of shards and the matrix from the plan job, which reads them from the recorded times.
func TestCI_TheShardJobsAndTheCoverageJobTakeTheSplitFromThePlanJob(t *testing.T) {
	t.Parallel()

	workflow := readCIWorkflow(t)
	steps := stepsOf(t, "ci.yaml", "plan")
	at := stepNamed(steps, "Plan the flow shards from the recorded times")
	require.GreaterOrEqual(t, at, 0)

	assert.Equal(t, `make -s ci-shards >> "$GITHUB_OUTPUT"`, steps[at]["run"])
	assert.Equal(t, map[string]string{"shards": "${{ steps.plan.outputs.shards }}", "slices": "${{ steps.plan.outputs.slices }}"}, workflow.Jobs["plan"].Outputs)
	assert.Equal(t, "${{ fromJSON(needs.plan.outputs.slices) }}", workflow.Jobs["test-shards"].Strategy.Matrix.Slice)
	assert.NotContains(t, workflow.Env, "FLOW_SHARD_COUNT", "no fixed number beside the plan")

	for _, job := range []string{"test-shards", "test"} {
		assert.Equal(t, "${{ needs.plan.outputs.shards }}", workflow.Jobs[job].Env["FLOW_SHARD_COUNT"], job)
		assert.Contains(t, fmt.Sprint(workflow.Jobs[job].Needs), "plan", job)
	}
}

func TestFlowShards_CIGivesTheSmallestMultipleOfThreeThatKeepsEachShardUnderItsShareOfTheLimit(t *testing.T) {
	t.Parallel()

	// Seven tests of 405 s under a limit of 810 s: three shards put three of them in one, six shards hold two at most.
	times := putText(t, filepath.Join(t.TempDir(), "times"), "405.00 TestA\n405.00 TestB\n405.00 TestC\n405.00 TestD\n405.00 TestE\n405.00 TestF\n405.00 TestG\n")

	out, err := runFlowShards(t, "ci", times, "18m", "2")

	require.NoError(t, err, out)
	assert.Equal(t, "shards=6\nslices=[\"1/4\",\"2/4\",\"3/4\",\"4/4\"]\n", out)
}

func TestFlowShards_CIRefusesATestThatIsLongerThanItsShareOfTheLimitAndADurationItCannotRead(t *testing.T) {
	t.Parallel()

	times := putText(t, filepath.Join(t.TempDir(), "times"), "811.00 TestA\n")

	out, err := runFlowShards(t, "ci", times, "18m", "3")

	require.Error(t, err, out)
	assert.Contains(t, out, "300 shards are not enough")

	out, err = runFlowShards(t, "ci", times, "soon", "3")

	require.Error(t, err, out)
	assert.Contains(t, out, "cannot read the duration soon")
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
		assert.LessOrEqual(t, total, limit, "shard %s of %d: split its longest test", shard, shards)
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
