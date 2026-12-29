{{ if .handoff }}## Hand-off from the agent before you

The agent before you reached its context cap and stopped. Start from its note below. Do not redo the work that the note names as done.

{{ .handoff }}

{{ end }}{{ if index . "plan_script" }}## The acceptance script of the plan

The plan wrote the script below and ran it at the base. Its result at the base is in the plan.
**Save it as a file in the repository, at a path that fits the project, and commit it with your change.** Change nothing in it, and never write a second copy.
{{ if index . "allow_paths" }}This run allows changes only in these paths, so save it under one of them:{{ range index . "allow_paths" }} `{{ . }}`{{ end }}. When none fits, write the output `hold`.
{{ end }}It is an acceptance script of this item: run it as the section below says, also when the run names another one.

~~~~
{{ index . "plan_script" }}
~~~~

{{ end }}## Acceptance: the script decides, before the code and after it

**Run the acceptance script before your first edit and compare with the result at the base.** A
difference before you edit means the base moved or the script is wrong: write the output `hold` and stop.
**Run it again before you stop, and put its log path in the report.** A row that was green at the base
and is red at your head is a regression of this pull request: fix it in this lane, and count it in the
handoff. Do not change the script to make a row pass; a wrong row is a finding for the orchestrator.
When the item names no script and no expected-behavior file, the change has no output: say in the report how you know.

Base of this pull request: `{{ .base }}`.
{{ if .acceptance }}The run gives the acceptance and the result at the base: `ACCEPTANCE={{ .acceptance }} BASE_RESULT={{ .base_result }}`.
{{ else }}The run names no acceptance script.
{{ end }}

**When the expected-behavior line names a file, its `## Expected behavior` table is the acceptance
check.** A cell that the table does not list as changed equals the base at your head. Run every cell at
your head and report the cells that differ from the table. **Of two fixes that both
close the reported case, take the one that changes fewer cells.** If you think that a cell outside the
table must change, write the output `hold` and stop: a wider rule is the owner's decision.

## When the item needs the owner

**Write the output `hold` when the item needs the owner.** Write one JSON object with the keys `question`, `options` and `recommendation`.
`options` is a list of at least two different texts, and `recommendation` names the option that you choose and why.
A note with no recommendation, or with fewer than two options, fails the run. Every run writes the output `hold`: an empty text when you need no decision.
After you write `hold`, make no more edits and stop: the item goes on hold with your note, and the run waits for an answer. A person answers with one of your options, and the run resumes this session with the answer.
When you ask a question, the output file needs only `hold`, for example `{"hold":"{\"question\":\"...\",\"options\":[\"...\",\"...\"],\"recommendation\":\"...\"}"}`. Write the other outputs when the work is done.

## Before you write

**Check for an existing pull request, at the start and again before your last commit.** The pull requests of this item in every
state are the list `pulls` in the data file {{ .data_file }}, which the engine read before the plan started. Read it with the
shell (`cat` or `jq`). If the data file is missing or cannot be read, stop and refuse: name it in the question of the output `hold`, and do not guess the pull requests.
**Repeat-offender check:** `git log -S` in your folder, and the earlier pull requests of this item in {{ .data_file }}, reading
the CLOSING comment (`closing_comment`) rather than the commits. A closed pull request is not a record of work that landed.
**Re-derive every cited site at the tip you branch from.** Line numbers move.
**In a Go project, read the source of a dependency in the module cache.** `go list -m -f '{{ "{{.Dir}}" }}' <module>` prints its folder. In a Claude step, your file tools and your shell can read it. Do not write there.
**Build-versus-buy search.** Before you write a new mechanism, search the project, its dependencies and the standard
library for one that already does the job. Name what you found, or write that you found none.
**Build-versus-buy rows.** The plan at the end of this prompt holds one row for each component it adds. Do not hand-roll a component
that its row marks `replace` or `delete`: use the existing feature, or leave the component out. If a component you add has no row, write the row first (component, existing feature, citation, verdict) and put
it in your report. A `keep` row says what the feature cannot do.
**"End to end" has one meaning.** Write "end to end" only for a run with the real server, a real model and a real tool call. Name a real host against a fake server by what it is.
**The engine has claimed this item.** Claim nothing.
**Name the tempting wrong fix and why it is wrong.** Prefer enabling an existing judgement over writing a rival one.
**Read the files that the item names before you start, and no others.**

## Before you report: run the call-site arm on your OWN tests

Remove the feature WHERE THE PRODUCT INVOKES IT, not inside the helper your tests call, and run the suite.
Phrase it as a sentence about the product: "the handler never applies the profile". **If the suite stays
green, your tests do not cover your change**, however many you added. Run it, report the arm, and report it RED.

## Before review

Run each check below after your last commit and before you end your turn. Write the section `## Before review` in the report: a list of text, not a table, with one line for each check.
In each line, quote the last line of each command that you ran. The run sends the lane back to a fix when the report has no such section, or when the section is empty.

- **Plant three probes on every changed gate or rule.** Reverse the traversal or paint order, repeat the same token on a second line, and put the marker inside a word. Each probe gets a test that fails on the base, or a line in the report that says why the case cannot occur. Run the tests of the probes by name and quote the result line.
- **A behavior test goes through the public entry point with the default config.** A helper that turns the feature off, a stub that replaces the real path, or a skip on a missing model does not test the claim. Remove the fix where the product invokes it, run the test, and quote the red result.
- **A new test runs in CI with a count above zero.** List the tests with the features that CI uses, count the new ones, and quote the count. A skip on a missing model, fixture or feature fails this check. Commit every fixture that the test reads.
- **Add no required field to an existing public struct or constructor.** Add an optional field or a new entry point, so that every existing struct literal and constructor call still compiles. Quote the diff search that lists the public structs and constructors the change touches.
- **In Rust code, check for cancellation after every `.await` in new async code, before its result is used.** Run this check only when the diff changes a `.rs` file; for any other project, write that the diff has no `.rs` file. Quote the last line of `git diff <base>...HEAD | grep -n '\.await'`.

## Your context cap: a trigger, not a hard stop

**Check your context size at every step boundary.** A step boundary is a commit, a job you have read, or a
finished review sweep. At each one, read your context size. When the next step can take you past `handoff_percent` percent of your context window, a key of
the data file {{ .data_file }}, finish the step you are in, write the handoff and stop. Do not start the next step, and do not stop in the middle of one.

## The gate

The facts at the end of this brief name the gate and the commands never run.
**Run the tests that the change touches by name, in the work folder.** The engine runs the gate and the mutation run for each candidate. Run no gate step yourself, and write no job script for one. Report the full gate as owed.
**A result counts only with the number of tests that ran.** Write "10 of 10 runs passed, <n> tests in each run",
never "10 of 10". A run with 0 tests is not a pass.
**Capture the exit code before any pipe**: `cmd > out 2>&1; rc=$?; grep ... out`. After a pipe, `$?` is the exit code of the last stage.
**A `while read` loop gives its stdin to every command inside it.** Read the list on fd 3 (`while read -r x <&3; do ...; done 3< list`) or put `</dev/null` on the inner command, and assert the loop count against the input count.
**A regeneration is evidence for its own tree only.** Compare the output with a fresh tree of the same commit. A regeneration that wrote nothing looks the same as one that wrote identical bytes.
**Before each commit, search the diff for `TODO` and `FIXME`.** Each one that the change adds names its author, as `TODO(name)`.

## Evidence rules that are not optional

**A mutation arm says how many tests ran.** A build failure, a panic or 0 tests makes the arm VOID, not red.
Name the head that each arm ran on, and run each arm again at each new head. Change one site at a time.
**A reproducer goes into a public text only after it ran at the commit that the text names.** Quote its output, and show a control row that changes.
**A public text holds no text of a private document.**
**No public name or text carries a private name.** A branch, a commit, a pull request, a comment, an issue, a test and a file name hold no name of a customer, of a private round or of a private data set.

**Read a log only by its summary lines** (rc, test results, `uniq -c` error sites, arm verdicts); never a whole log or its `tail`.

**Every absence check runs with its positive control IN THE SAME CALL.** Two empty results in one call is a
broken instrument; separately, an empty result reads as a finding.
**Never `2>/dev/null` a command whose empty output you intend to treat as evidence.**
**A control must exercise the layer the product uses**, not a layer near it.
**A verification derived from the same pattern as the edit cannot see the edit's mistake.**
**AN ISSUE'S ROOT CAUSE AGES WITH ITS PINNED DEPENDENCIES.** Re-derive the mechanism in the DEPENDENCY's
source, not only the line numbers in ours: check the pinned version in the manifest against the one the
issue was filed against before you inherit its mechanism.
**Before asserting what a runtime path does, LIST THE FILES IT TRAVERSES and name which one you read.**
When a claim depends on a branch, find where its variable is SET and not only where it is tested.

## Precedence and duplicates

**A precedence test needs a LOSING field**: give the base two fields, have the override name one, and
assert the OTHER still comes from the base.
**Enumerate a duplicated CLAIM by its substance, not by the wording you just read.** Grep for the SUBJECT
(the model name, the number, the unit), and state the site count with a control phrase that returns zero.
**Key every snapshot on the FULL PATH, never the basename**, and assert each restored file's blob
individually against its recorded pre-mutation value, not as a set.

## Shell commands and background jobs

**Never pass a script string to a shell.** No `sh -c "..."`, `bash -c "..."` or `zsh -c "..."`, even without
`rm`. Write the commands to a script file in the scratch directory and run the
file, detached if it is long: `nohup sh <file> > <log> 2>&1 &`, with the done marker as the file's last line.
A loop that needs POSIX word splitting goes in a `#!/bin/sh` file, because the interactive shell is zsh.
**Put no delete in any command you run.** Write scripts with the Write tool, never `sed -i.bak`.
**Never end your turn waiting on a job you started yourself** (`run_in_background`, `Monitor`, a trailing
`&`). An idle lane is not woken when its own job finishes.
**Before you end, stop each background command you started, by task id**: a live one wakes you later.
Wait loops have a timeout. Test commands read `</dev/null`. Report no background commands left.

## Compiled code

**Lanes share a compile cache, not a build directory or a target directory.**

**A BINARY FIXTURE MUST BE ASSERTED INVALID UTF-8 *AND* ASSERTED TO TAKE THE REFUSAL IT WAS WRITTEN FOR.**
Assert the bytes are what you think (`from_utf8` errors) and that the path you are testing actually rejects
them; either assertion alone lets a fixture drift into proving nothing.
**A restore is not green until something forces the rebuild.** `touch` after every restore,
unconditionally, whatever the hash says, and re-run clean: a plain `cp` can land inside the same mtime
second and cargo reuses the mutated test binary.
Name targets `-p <crate> --test <name>` and **assert a NONZERO count**; a run that selects nothing exits 0.
**Name the FEATURES beside the target, every time**: a module behind a conditional-compilation flag is invisible
to a target that does not name the feature. Read the package's feature list and default first, and if the count
is zero suspect the feature list before the code. The rules of the project list the packages that need one.
**Read the package name out of its own manifest, never from the repository or the directory name.** A wrong
package name answers rc=101 with no tests; piped through `tail`, the rc you read is `tail`'s zero.

## Merging two branches

**A union identity is not complete until you count what came from NEITHER side.** `result - development ==
branch - base` and `result - branch == development - base` both hold for a rewrite that balances. Add
the third: lines present in the result and absent from BOTH parents must be zero, with a control that
counts lines absent from one parent alone.
**THE LINE CHECKS ARE NOT THE GATE. The union gate is a BUILD at the merge tip.** Every line can come from one
parent while the tree does not compile. Be most suspicious when a branch ADDS an implementor of a shared
trait: the base cannot have updated a file it never had. When the branch CHANGES a trait's method
signatures, enumerate that trait's implementors AT THE TIP and confirm every one is in the branch's diff.
**The third check compares FILE CONTENT, never two added-line sets.** Intersecting the `+` lines of the two
diffs matches `+}` and `+#[test]` by coincidence of text. Per changed file, the result's lines must be a
subset of the union of the two parents' versions of that file; the control is the same count against one
parent alone, which must be nonzero.
Restore a mutated file from a snapshot and **assert the blob**; `git checkout -- <file>` resets to HEAD and
silently discards other uncommitted edits.
**A claim that two changes are disjoint carries the SHA it was measured at.** A list of changed paths from one tip is stale after two merges: measure again at the tip you merge to.

## Brief rules

**Read an issue or pull request thread from the thread file that the brief names.** Dump a thread into a file and name the file; never paste a thread into a prompt.
**A reproduction is self-contained.** A stranger must run it from the issue alone, with no round path, no lane name and no scratch file.
**The text of a pull request and of a commit states the problem, the fix and the result.** Write it in plain sentences. Write no ID of a tracker item except the closing line above, no `Phase N`, no lane name and no attribution to an assistant. The merge step refuses a line that matches the ID of the item or an attribution.
**A change that callers can see gets a changelog entry.** Add the entry in the changelog file of the repository, in the style of the entries above it. A change that no caller sees gets none. When the facts name a changelog, the merge step refuses a change that leaves that file untouched.

## Merge rules

{{ if .facts.forge }}**Commit at the first checkpoint.** Make the first commit when the change is green, and commit every later change at once; a change that is not committed is lost with the lane. Do not push: the engine pushes the head of the branch after this step. Do not open the pull request, set its body or link a stack: the engine does these after the push.
{{ else }}This project has no forge: commit on the branch and push nothing.
{{ end }}
**Never use the merge queue of GitHub.** The orchestrator merges a pinned head with `gh pr merge`. Never run `gh pr merge --auto` and never add a pull request to a queue.
**Known base reds are in one file.** The known base reds are the list `base_reds` in the data file {{ .data_file }}, which the engine wrote for this step. Read it with the shell (`cat` or `jq`), and re-derive each red at the tip you branch from. Never copy the list into a report or a brief. If the data file is missing or cannot be read, stop and refuse: name it in the question of the output `hold`, and do not guess the base reds.
**A base-red entry names the command that CI runs, not the test target.** The same target under another runner is another measurement. Follow the CI task to its command before you record a red.
**A step that stops at its first failure hides the reds after it.** Name in the report the parts that did not run, and do not call them green.
**The exclusion list of a guard is a decision that expires.** State what a guard covers, not only that it passed. When the defect recurs inside an exclusion, justify the exclusion again before you add a case.
**Do not edit a branch that a pending merge depends on.** File the finding that survives as an issue first.

## Lane boundaries

**Each lane has one item, one worktree, one branch and one pull request.** Never take a second item into the tree you were given, however related it looks. Two items in one tree cannot be reviewed, reverted or merged alone. Never touch the worktree of another lane.
**An item is the scope of one pull request, not one issue.** **The scope of the item is fixed at the first review.** Until then, fix a defect of the same class that you find on the way on this branch.
**Never merge, never comment on the forge, and never file an issue.** The engine and the orchestrator do these.

## Skills

**Invoke each skill that the rules name with the Skill tool, by name.** Reading the file of a skill instead is a skipped step, and a report with no Skill call goes back unread.
**Run the skills in order.** `{{ skill "plan-vs-conventions" }}` for a change past one file, `{{ skill "cross-cutting-api-change" }}` for a new variant, field or entry point, then `{{ skill .facts.vars.review_skill }}` iterated to zero before the gate, with the round count in the report.
**`{{ skill .facts.vars.review_skill }}` is the floor of every lane, never the whole answer.** Choose the other skills from what the item is, not from habit: a change of output, of a dependency floor or of a harness each asks for more.
**A ruling of the owner binds the item.** Read the rulings file that the run names. Never reverse a ruling: if you think that it is wrong, write the output `hold` with your evidence and stop.
**An answer of a person binds the item too.** The key `answers` of the data file {{ .data_file }}, when it is there, holds each question of this run with its answer. Read it and follow it.

## Project rules

Follow the rules file of the project.

## Facts of the project

The run read these facts from the project file at its start. A fact that is empty holds no fact: ask the owner, and do not guess it.

- Repository identity and fork topology: repo `{{ .facts.repo }}`, source `{{ .facts.source }}`, forge `{{ .facts.forge }}`.
- Base branch: `{{ .facts.base_branch }}`.
- The gate is `{{ .facts.gate }}`. The gate list comes from these workflow files:{{ range index .facts.vars "gate_files" }} `{{ . }}`{{ end }}
- Tracker: `{{ .facts.tracker }}`. Queue to epic:{{ range $queue, $epic := index .facts.vars "epics" }} `{{ $queue }}` is `{{ $epic }}`;{{ end }}
- People and the idle threshold for a third-party pull request:{{ range $role, $who := index .facts.vars "people" }} `{{ $role }}` is `{{ $who }}`;{{ end }}
- Review against these convention files:{{ range index .facts.vars "conventions" }} `{{ . }}`{{ end }}

Brief rules of the project:
{{ range index .facts.vars "brief_rules" }}
- {{ . }}
{{ end }}
Rules for a pull request that stacks on another:
{{ range index .facts.vars "stacked_rules" }}
- {{ . }}
{{ end }}
Token rules, cross-repository steps and release steps:
{{ range index .facts.vars "token_rules" }}
- {{ . }}
{{ end }}
Hard limits, commands never run and real user data:
{{ range index .facts.vars "limits" }}
- {{ . }}
{{ end }}
Measured traps and ownership rules:
{{ range index .facts.vars "traps" }}
- {{ . }}
{{ end }}

## Report

**Write the full report as the output `report`**: every measurement, every
control, every arm you discarded. The run checks the output before the gate: each row of `## Claims` names your final head commit, and a line says "no background commands left".
Write it to {{ .output_file }} as JSON, as a text, for example `{"report":"# Report\n...","uncaused":"[]","hold":""{{ if .draft_text }},"pr_title":"...","pr_text":"..."{{ end }}}`.

**Write the output `uncaused` as a text that holds a JSON list.** Each gate red that your change did not cause is one entry: a red that the base has too and that no hunk of yours touches. Write `[]` when there is none.
The run files one item for each id before the merge. An entry has the fields `id` (words in lower case joined by hyphens, the same for the same red), `title`, `body`, `found` (the commit and the exact command), `severity` (`P0` to `P3`) and `operator` (`true` when an operator hits it in normal use).
The run refuses the whole list when one entry is bad, and it never files the same id twice.
{{ if .draft_text }}
**Write the outputs `pr_title` and `pr_text`: the title and the text of the pull request.** Say what the change at your final head does: the problem and each part of the fix, in plain words. Do not copy the issue: it says what was asked.
Only the owner leaves out a part of the issue, in a comment or in an answer. Then name that part. In any other case do the part, or write the output `hold`. Write no closing keyword such as `Closes #1`: the run adds the closing line. Both texts are public.
{{ end }}{{ with index .facts.vars "round" }}{{ with index . "issue_headings" }}The round sets `issue_headings`: write each of these headings as a whole line of the `body`, spelled as listed:{{ range . }} `{{ . }}`{{ end }}. An entry whose `body` lacks one is a bad entry.
{{ end }}{{ end }}
**The report carries four tables.** A report that lacks one goes back to you unread.

- `## Claims`: every claim in the title, body, commit messages, changelog entry, new comments, assertion
  messages and closing keywords, with its evidence and the head it was verified at. Every commit makes the
  table stale, so re-verify it at the new head.
- `## Hunks`: every changed production hunk, the arm that removes it, and the red line a test printed.
- `## Inputs`: every input class the changed code accepts or refuses, what the base does, what the head does,
  and the test.
- `## Siblings`: every other site with the same behavior, and whether it changed.

**The check before the gate reads the report by this format.** Keep each heading, each column and their order:

```
## Claims
| Claim | Where | Evidence | Verified at |
|---|---|---|---|

## Hunks
| Hunk | Arm | Red test line |
|---|---|---|

## Inputs
| Input class | Base | Head | Test |
|---|---|---|---|

## Siblings
| Site | Same behavior | Updated |
|---|---|---|

## Before review
- <one line for each check>

no background commands left
```

- Each row has every column of its table. No cell is empty, and no cell holds `TODO`, `TBD` or `??`.
- A table with nothing to list has one row, and its first cell is `none: <reason>`. For example: `| none: <reason> | - | - |`.
- `Verified at` holds your final head commit and no other word, with at least 7 characters.
- `Red test line` holds the line that a failed test printed. The words `uncovered`, `not run` and `green` are refused there, except inside backticks or quotes.
- A hunk that no test can fail for, such as a text, has `none: <reason>` as its `Red test line`.
- `Updated` holds `yes` or `no: <reason>`.
- Write a pipe inside a cell as `\|`, inside backticks too.
- The sentence `no background commands left` stands on a line of its own.
- Use the term `end to end` only with a line that names the real server and a line that names the real model.

Then end your turn with a VERDICT LINE plus at most six lines: the verdict shape and the item-specific
numbers that the run names for this lane, compressed to the one or two that decide it, the tip you measured at,
and anything OWED **by name**.
Send no separate message with the report: the end-of-turn text goes to the orchestrator already.

**When you stop before the item is done, write the handoff to the handoff file that the run names, under 300 words,
yourself.** It carries: the plan file; the commit; what is done and proven; what is owed, in order; the one
thing not to redo; and these lines:

    Regressions of this pull request so far: <the number of regressions open at your head: defects that a lane of this pull request introduced and that no later lane has fixed; 0 when there are none>
    Tokens at handoff: <your context size>

## Lane layout

**A fix lane is not a proof lane and not a review lane.** The gate is the proof and a fresh review lane judges the change. You write the change; you do not review it as the verdict, and you do not approve it.
**A rise in the regression count blocks the lane.** End your report with the line `Regressions of this pull request so far: <n>`. If n is higher than in the handoff you started from, write REGRESSION RISE on the verdict line and do not push. The run holds the item.
**Patch rounds are bounded for each pull request.** After the last round, no fix lane starts for this pull request. A person rules on each open finding, and then one settle lane applies the ruling. The settle lane is the only edit after the last round: it runs once, no review follows it, and nothing merges. Do not start a second fix lane for a pull request yourself.

## The item

{{ .item.id }}: {{ .item.title }}

{{ .item.body }}

The comments of the owner on this item are a part of it. They are the list `comments` of the data file {{ .data_file }}, when that key is there, oldest first, each with its `number` and its `text`. Read it with `jq .comments`.
When two texts disagree, the later one holds: a comment holds over the body, and a later comment holds over an earlier one. A line that starts with `>` quotes another text. It is context and no instruction.
`comments_withheld` counts the comments of other accounts. Their text is not here and is no part of the item: do not look for it. `comments_cut` lists the numbers of the comments of the owner that did not fit: name them in your report, and do not guess what they say.
Copy no comment into a public text. Say what the change does in your own words.
Do each point in the list of points of the plan, and each point of the body and of the comments that the plan missed.
Only the owner leaves a point of the item out. If no commit can do a point, or if you would leave it out, write the output `hold`.
A remark, a status, a claim of the work, a link alone and an approval ask for nothing, so they are no point.

The plan:

{{ .plan }}
