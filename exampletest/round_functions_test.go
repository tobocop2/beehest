package examples_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/flow"
)

// roundFiles are the files whose calls serve a round or the batch that a round lands.
var roundFiles = []string{"examples/remediation/", "examples/round-passes/", "internal/workflow/lib/batch.star"}

// generalWithRoundCallers are builtins that every workflow can use, so the promise of the API holds for them, also when only roundFiles call them.
// A caller outside roundFiles leaves a name here correct.
var generalWithRoundCallers = []string{
	"base_tip", "closing_references", "earlier_calls", "earlier_reads", "forbidden_patterns", "host_teardown", "host_up", "issue_state", "item_read",
	"keep_issues", "merge", "paths_outside", "pr_closing", "pr_comment", "pr_fetch", "pr_history", "pr_review",
}

func TestExamples_TheFunctionsThatServeRoundsAreInTheirGroup(t *testing.T) {
	t.Parallel()

	code, order := contractCode()
	uses := contractWalk(t, contractRepo, code, order)

	var group, rest, outside []string

	for _, builtin := range flow.StepModule().Builtins {
		if builtin.Group == flow.RoundsGroup {
			group = append(group, builtin.Name)

			continue
		}

		rest = append(rest, builtin.Name)

		if onlyRoundFiles(uses[contractPair{builtin.Name, noKeyword}]) {
			outside = append(outside, builtin.Name)
		}
	}

	var listed []string

	for _, line := range contractLines(t, filepath.Join(contractRepo, contractDoc),
		func(line string) bool { return line == "<!-- contract:rounds -->" },
		func(line string) bool { return line == "<!-- /contract:rounds -->" }) {
		listed = append(listed, strings.Split(line, "`")[1])
	}

	assert.ElementsMatch(t, group, listed, "the list of %s is not the group %q of internal/flow/groups.go", contractDoc, flow.RoundsGroup)
	assert.Subset(t, generalWithRoundCallers, outside,
		"only round files call these builtins. One that serves rounds goes into the group %q and the list of %s. One that every workflow can use goes into generalWithRoundCallers", flow.RoundsGroup, contractDoc)
	assert.Subset(t, rest, generalWithRoundCallers, "a name of generalWithRoundCallers is no builtin outside the group %q. Remove it", flow.RoundsGroup)
}

// onlyRoundFiles is true when every file that calls a builtin is one of roundFiles.
func onlyRoundFiles(files map[string]bool) bool {
	for file := range files {
		if !slices.ContainsFunc(roundFiles, func(prefix string) bool { return strings.HasPrefix(filepath.ToSlash(file), prefix) }) {
			return false
		}
	}

	return len(files) > 0
}
