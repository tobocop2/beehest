package flow

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/step"
)

// RoundsGroup is the group of the builtins that serve rounds. The promise of the API does not cover them.
const RoundsGroup = "Rounds (can change in any release)"

// roundsNotice ends the text of each builtin of RoundsGroup, so the documents and the editor stubs say it.
const roundsNotice = " It serves rounds and can change in any release."

// blockList holds what the generated documents show of each builtin. A line in brackets starts a group, and each line below it is `name: sentence`,
// with `forge` after the name for a builtin that reads or writes a forge. The order of the lines is the order of the documents: the ones to learn first
// are at the top of their group. The generator refuses a builtin that is in
// no line, and a line that names no builtin. NeedsForge changes no refusal of the engine: a test of cmd/beehest runs each builtin in a project with no forge.
const blockList = `
[Do work]
agent: Run one agent step and return what the agent wrote.
command: Run a program as a recorded step and return its stdout, stderr and rc.
gate: Run your tests, or a program that you name, and report if they pass.
write: Change a system outside the run, with a read-back and an undo.
sandbox: Make a sandbox for a command step.
host_up: Start the build host of the project, if it is not up.
host_teardown: Stop the build host that this chain of runs started.
[Wait and talk]
wait: Ask the owner a question and return the answer, or timed_out true at the deadline.
sleep: Pause the run for a set time.
send: Send a message to a parent run, a child run or an item.
recv: Wait for the next message of a topic.
publish: Set a value that the parent run can read.
progress: Read the values that the child runs published.
stream: Read the agent stream of a child run.
[Run many]
spawn: Start items as runs of the same workflow.
gather: Wait for child runs and return their results.
first_of: Wait for the first ended run, message or timeout.
cancel: End one child run and its children.
run_read: Return the last run of each item, and the free slots.
lease_take: Hold a named lease of the project across steps.
lease_release: Free a lease that this run holds.
[Deliver]
push: Push a commit to a branch. The engine does it, not the agent.
pr_open forge: Open the draft pull request of the item.
pr_review forge: Post a review on a pull request, at the commit that you read.
merge forge: Merge a group of pull requests in order.
pr_checks forge: Read the checks of the head of a pull request.
pr_feedback forge: Read the reviews and review threads of a pull request.
pr_thread_resolve forge: Resolve one review thread.
pr_comment forge: Comment on a pull request.
pr_edit forge: Replace the title or the body of the pull request of the item.
pr_read forge: Read the pull request of an item.
pr_state forge: Read if a pull request is open, closed or merged.
pr_fetch forge: Fetch the head of a pull request.
pr_list: List the open pull requests.
pr_merged: List the pull requests that were merged into a base.
pr_history: List every pull request of an item.
remote_branch: Read if the remote holds the branch of an item.
pr_closing: Return the issues that a merge would close.
preflight forge: Check that the pull request of the item can go on.
push_tag: Push a tag. The push never moves a tag.
base_tip forge: Fetch the base branch and return its newest commit.
[Items and issues]
item_read: Read the item of the run, or its parent.
item_list: List the open items of the project.
item_create: File a new item in the tracker.
item_comment: Comment on an item.
item_status: Set an item to open, closed or hold.
item_stop: Record why an item stopped.
issue_state: Read if an issue is open or closed.
issue_edit forge: Change the labels or the milestone of an issue or pull request.
issue_assignees forge: Return who holds an issue.
keep_issues: Find the issues that a line says to keep open.
closing_references: Find the issues that a text closes.
[` + RoundsGroup + `]
round_pass: Read the current pass of a round and its open runs.
next_pass: Queue the next pass of the round.
round_cut forge: Cut the next round branch.
round_sync forge: Merge the trunk into the round branch through a pull request.
round_land forge: Merge that sync pull request.
integration_pull forge: Find or open the integration pull request of a round.
pr_take forge: Post a notice on another person's pull request, or take it over.
ci_sweep: Cancel or rerun Actions runs, if the project sets vars.ci_once.
hand_off forge: Mark pull requests ready and wait until each is merged or set aside.
landing_proof forge: Check that each merged pull request is on the base.
[Read the run and match text]
facts: Return the facts of the project.
env: Read an environment variable of the engine.
now: Return the time in UTC.
earlier_calls: Count the calls of a step in earlier runs of the item.
earlier_reads: Return the results of earlier steps.
patched: Let a changed workflow keep the old path for open runs.
struct: Make a struct from any keywords.
paths_outside: Return the paths that no allowed pattern matches.
forbidden_patterns: Find which forbidden patterns a text matches.
`

// blockRow is the line of one builtin in blockList.
type blockRow struct {
	line, group, summary string
	forge                bool
	rank                 int
}

// blockRows reads blockList by builtin name.
func blockRows() map[string]blockRow {
	rows, group := map[string]blockRow{}, ""

	for line := range strings.SplitSeq(blockList, "\n") {
		if title, found := strings.CutPrefix(line, "["); found {
			group = strings.TrimSuffix(title, "]")

			continue
		}

		if head, summary, found := strings.Cut(line, ": "); found {
			name, forge := strings.CutSuffix(head, " forge")
			rows[name] = blockRow{line: line, group: group, summary: summary, forge: forge, rank: len(rows)}
		}
	}

	return rows
}

// described sets the group, the sentence and the forge need of each builtin and puts the builtins in the order of blockList. A builtin in no line gets no group, and
// stale holds each line that names no builtin. The generator of the documents refuses both.
func described(builtins []step.Builtin) (sorted []step.Builtin, stale []string) {
	rows := blockRows()

	for i := range builtins {
		row := rows[builtins[i].Name]
		builtins[i].Group, builtins[i].Summary, builtins[i].NeedsForge = row.group, row.summary, row.forge

		if row.group == RoundsGroup {
			builtins[i].Doc += roundsNotice
		}
	}

	slices.SortStableFunc(builtins, func(a, b step.Builtin) int { return cmp.Compare(rows[a.Name].rank, rows[b.Name].rank) })

	return builtins, staleLines(rows, builtins)
}

// staleLines lists the lines of rows that name none of the builtins, in their order.
func staleLines(rows map[string]blockRow, builtins []step.Builtin) []string {
	for _, builtin := range builtins {
		delete(rows, builtin.Name)
	}

	var lines []string

	for _, row := range slices.SortedFunc(maps.Values(rows), func(a, b blockRow) int { return cmp.Compare(a.rank, b.rank) }) {
		lines = append(lines, row.line)
	}

	return lines
}
