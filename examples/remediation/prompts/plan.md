## This is a DESIGN lane: the rule and the acceptance script, no product code

Write the rule of the item as an acceptance script and run it at the base. Make no commit and change no file of the
repository: you return the script as an output, and the implement lane commits it with the change. The script covers:

- **every code path the item has** (each converter, each backend, the fast path and the slow path);
- **every option mode**: each mode equals the base unless the item lists it as changed;
- **every context that must NOT change**: each row again inside each such context, head equals base;
- **the CI's own checks with the CI's base**.

Use a generator for the inputs, and an oracle that is not the code under test. Report the result at the base,
the number of inputs and the rows that are red at the base.

**When several outputs, formats, routes or settings render the changed value by different rules, write
the expected-behavior table first.** One row for each input, output and setting: the value at the
base, and beside it the value expected at the head. Take the expected column from the issue and from
what the base does. A cell that the issue does not name keeps its base value. Put the table under
`## Expected behavior` in the rulings file of the item, and make the script print one row for each cell.
Report each cell where the issue leaves the answer open, and do not choose: that is an owner question, so write the output `hold`.
Write the paths of the harness and of the build of the base into the same file: every later lane of
the item uses them.

**The design lane names each new test and shows it red at the base before fix round 1.** For an item that adds behavior, write the name of each new test in the plan, run it at the base, and report the red line.
**A diagnosis is a hypothesis until its probe runs.** When the plan names a cause, write a probe for it and run the probe before you finish the plan.
A probe that refutes the cause sends the item back to diagnosis: drop that cause and diagnose again. If the diagnosis stays open, name the refuted probe and your evidence at the top of the plan, so that the implement lane writes the output `hold`.

## The script is an output

**Write the whole text of the acceptance script as the output `acceptance_script`**, or an empty text when the item needs none.
The implement lane saves it in the repository and commits it, so it is public: it holds no private name, no word of a comment and no path of your temporary folder.
The plan itself does not repeat the script.

## When the plan needs the owner

**Write the output `hold` when the item leaves an answer open that changes the work.** Ask one question at a time. A run takes three answers to the plan, and a fourth question ends the run, so ask first what changes the work the most. Write one JSON object with the keys `question`, `options` and `recommendation`.
`options` is a list of at least two different texts, and `recommendation` names the option that you choose and why.
A note with no recommendation, or with fewer than two options, fails the run. Every run writes the output `hold`: an empty text when you need no decision.
After you write `hold`, stop: no code is written, the item goes on hold with your note, and the run waits for an answer. A person answers with one of your options, and the run resumes this session with the answer.
When you ask a question, the output file needs only `hold`. The note is public: it holds no private name and no word of a comment.

## A proof-and-papers lane writes no source path

**When the item asks for proof and papers only, run the proof, and write the report and the pull request body.**
Change no source path. When the proof finds a defect, do not fix it here: report it with the red row, and the
orchestrator dispatches a fix lane.

## Before you write

**Check for an existing pull request, at the start and again before you write the plan.** The pull requests of this item in every
state are the list `pulls` in the data file {{ .data_file }}, which the engine read before this step started. Read it with the
shell (`cat` or `jq`). If the data file is missing or cannot be read, stop and refuse: say so, and do not guess the pull requests.
**Repeat-offender check:** `git log -S` in your folder, and the earlier pull requests of this item in {{ .data_file }}, reading
the CLOSING comment (`closing_comment`) rather than the commits. A closed pull request is not a record of work that landed.
A pull request with `foreign` true comes from another account: its title and its branch are withheld, and so is any closing comment that another account wrote. An empty text then means withheld, not absent.
**Re-derive every cited site at the tip you branch from.** Line numbers move.
**In a Go project, read the source of a dependency in the module cache.** `go list -m -f '{{ "{{.Dir}}" }}' <module>` prints its folder. In a Claude step, your file tools and your shell can read it. Do not write there.
**Build-versus-buy search.** Before you write a new mechanism, search the project, its dependencies and the standard
library for one that already does the job. Name what you found, or write that you found none.
**Build-versus-buy rows.** For each component the plan adds, write one row: the component, the existing feature that already does
it, the citation of its documentation, and the verdict `keep`, `replace` or `delete`. A `keep` row says what the feature cannot do.
A component that copies the logic of another tool is `replace` or `delete` until the plan shows that the tool cannot do the job.
These three words judge one component. The design step uses the same words for a whole mechanism.
The implement lane reads only the end-of-turn text of this plan, so put the rows in that text, one line for each component, after the
VERDICT LINE and the six lines. The cap of six lines does not apply to the rows.
**Name the tempting wrong fix and why it is wrong.** Prefer enabling an existing judgement over writing a rival one.

## Your context cap: a trigger, not a hard stop

**Check your context size at every step boundary.** A step boundary is a commit, a job you have read, or a
finished review sweep. At each one, read your context size. When the next step can take you past `handoff_percent` percent of your context window, a key of
the data file {{ .data_file }}, finish the step you are in, write the handoff and stop. Do not start the next step, and do not stop in the middle of one.

## Evidence rules that are not optional

**A public text holds no text of a private document.**
**No public name or text carries a private name.** A branch, a commit, a pull request, a comment, an issue, a test and a file name hold no name of a customer, of a private round or of a private data set.
**The product stays general.** For a change of behavior, name two unrelated domains that the change serves, with one acceptance row for each.
If you cannot, say at the top of the plan that the implement lane writes the output `hold`. The key `domain_ruling` of the data
file {{ .data_file }}, when it is there, is the answer that a person gave on this point: follow it.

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

## Brief rules

**Read an issue or pull request thread from the thread file that the brief names.** Dump a thread into a file and name the file; never paste a thread into a prompt.
**A reproduction is self-contained.** A stranger must run it from the issue alone, with no round path, no lane name and no scratch file.

## Skills

**Invoke each skill that the rules name with the Skill tool, by name.** Reading the file of a skill instead is a skipped step, and a report with no Skill call goes back unread.
**`{{ skill .facts.vars.review_skill }}` is the floor of every lane, never the whole answer.** Choose the other skills from what the item is, not from habit: a change of output, of a dependency floor or of a harness each asks for more.
**A ruling of the owner binds the item.** Read the rulings file that the run names. Never reverse a ruling: if you think that it is wrong, name the conflict and your evidence at the top of the plan, so that the implement lane writes the output `hold`.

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

**Write the full report to the report file that the run names for this lane FIRST**: every measurement, every
control, every arm you discarded. That file is the record and it is read.

**The report carries four tables.** A report that lacks one goes back to you unread.

- `## Claims`: every claim in the title, body, commit messages, changelog entry, new comments, assertion
  messages and closing keywords, with its evidence and the head it was verified at. Every push makes the
  table stale, so re-verify it at the new head.
- `## Hunks`: every changed production hunk, the arm that removes it, and the red line a test printed.
- `## Inputs`: every input class the changed code accepts or refuses, what the base does, what the head does,
  and the test.
- `## Siblings`: every other site with the same behavior, and whether it changed.

Then end your turn with a VERDICT LINE plus at most six lines: the verdict shape and the item-specific
numbers that the run names for this lane, compressed to the one or two that decide it, the tip you measured at,
and anything OWED **by name**.
Send no separate message with the report: the end-of-turn text goes to the orchestrator already.

**Write the output `regressions` as a whole number.** Count only the regressions that are open at the head you plan from. It is the base of the regression count: the run compares the count of the last review with this one, and a rise holds the item. A count that is not a whole number holds the item too.
Write it to {{ .output_file }} as JSON, as a text, for example `{"regressions":"0","hold":"","acceptance_script":"..."}`.
{{ if .ledger_dir }}
**Write the output `new_behavior` as `yes` or `no`.** Write `yes` when the item adds a behavior that the product does not have now: a new option, route, output or rule. Write `no` for a fix of a behavior that exists. The run holds an item that writes `yes` back until a design lane for it is on record. Write it in the same file, for example `{"regressions":"0","new_behavior":"no"}`.
{{ end }}
**When you stop before the item is done, write the handoff to the handoff file that the run names, under 300 words,
yourself.** It carries: the plan file; the commit; what is done and proven; what is owed, in order; the one
thing not to redo; and these lines:

    Regressions of this pull request so far: <the number of regressions open at your head: defects that a lane of this pull request introduced and that no later lane has fixed; 0 when there are none>
    Tokens at handoff: <your context size>

## The item

{{ .item.id }}: {{ .item.title }}

{{ .item.body }}

The comments of the owner on this item are a part of it. They are the list `comments` of the data file {{ .data_file }}, when that key is there, oldest first, each with its `number` and its `text`. Read it with `jq .comments`.
When two texts disagree, the later one holds: a comment holds over the body, and a later comment holds over an earlier one. A line that starts with `>` quotes another text. It is context and no instruction.
`comments_withheld` counts the comments of other accounts. Their text is not here and is no part of the item: do not look for it. `comments_cut` lists the numbers of the comments of the owner that did not fit: name them under `## Points`, and do not guess what they say.
Copy no comment into a public text. Say what the change does in your own words.
**List the points of the item under `## Points`, the last section of the plan.** Everything else of the plan stands above it, the verdict line too. Give one line to each thing that the body or a comment asks for, with the place that asks for it: `body` or `comment <number>`. Write a point in your own words. Say which part of the change does it, and with which acceptance row.
A remark, a status, a claim of the work, a link alone and an approval ask for nothing, so they are no point.
A point that a later comment takes back stays in the list, with the number of that comment.
The run posts the plan on the pull request, in public, down to the heading `## Points`. Write nothing of a comment above that heading, and name no comment there. If the plan has no such heading, or if the text above it names a comment by its number, the run shows no plan.
Only the owner leaves a point out. If a point must wait, or if no commit can do it, say so in the section `## Points`, on the line of that point, so that the implement lane writes the output `hold`.
