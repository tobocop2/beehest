# The workflow API

This page is the contract of the builtins and keywords that a workflow file can call. It lists every builtin and every keyword that the engine registers, the fields that `facts()` returns, and where an example uses each pair.

## The rule

Every builtin and every keyword that the engine registers has one use in `examples/` or in the embedded library `internal/workflow/lib`, and a test for that use. A pair with no use is removed. The test `TestExamples_EveryBuiltinAndKeywordHasAUse` in `examples/` enforces the rule. It reads the registry of the engine, the table below and every call in the Starlark files. It fails for these cases:

- A builtin or keyword of the code with no row in the table.
- A pair of the code that no call uses.
- A row of the table that names no builtin or keyword of the code.

The check reads the builtins from the list of step modules that the composition root passes. A test checks that the check accepts the names of a list, with a module that the engine does not know, and refuses a name that no module declares. The dry run (`beehest check workflow --dry-run`) runs the file with the same list, so a file that calls a builtin of a second module runs there too.

A use counts only when an entry reaches it. The entries are the code at the top of each file, the functions `main` and `finish` of each file that runs (a file that another file loads does not run), and each function that the keyword `entry` of a call lists. The keyword `entry` lists a string, a parameter that a call fills with a string, or a variable: a variable lists the strings of the values that it is bound to. A function is reached when reached code reads its name, in a call or as a value. The test binds each name with the resolver of `go.starlark.net`, as `beehest check workflow` does. A keyword of a call, an attribute, a local variable and a string are no reads. A function that no entry reaches gives no use. One exception stays: `pr_take` (all its keywords) is used only by `take_over` of the remediation example. No entry calls it yet, and #438 wires it in. The test names these pairs and fails when an entry reaches one of them, so the exception ends with #438.
Two more tests read this page. One checks that the Use column of each row gives the count of files and the first two files of the calls, and that the Change column holds `unchanged` or `#<number>: <text>`. The other, in `internal/flow`, checks that the table of `facts()` holds the ten fields that the check of workflow files and the `facts` struct hold.

A call uses a keyword when it names the keyword, when it passes the value at the position of the keyword, or when it splats a dict that the same file builds with that key.

## The editor stubs

`beehest workflow stubs --out <folder>` writes Python stubs of the builtins, so a Starlark language server can complete names and keywords and show docs. The server is an external program, such as `starlark-lsp start --builtin-paths <folder>`. beehest does not embed it, because the server needs cgo and the release builds with `CGO_ENABLED=0`.

The command reads the same list of step modules as `beehest check workflow`. It writes `beehest.py` and `json/__init__.py`. `beehest.py` has one `def` for each builtin and one parameter for each keyword, in the form `def name(keyword: type = None) -> NameResult:`. A builtin that has result fields in the registry (`Results`, the same list that `beehest check workflow` reads) also gets a class `NameResult` before its `def`, with one field for each name in the list, so the language server completes `result.field`. A builtin with no result fields returns `dict`. The command fails when two builtins with result fields give one class name, as `a_b` and `a__b` do. The keywords keep the order of the call. A required keyword that follows an optional one is keyword-only, behind a bare `*`. A docstring lists each keyword with its doc under `Args:`. A keyword with a default shows that default, and any other optional keyword shows `None`. `json/__init__.py` holds the functions of the `json` module of Starlark.

The text comes from the registry: the field `Doc` of a builtin and the fields `Doc` and `Default` of a keyword. A builtin or keyword with no `Doc` gets no docstring line. The module `flow` documents every builtin and every keyword. A test fails for an empty `Doc` in any builtin or keyword of the module, and a test fails when a `Default` differs from the value that the call takes when it leaves the keyword out.

The config folder also holds a copy of the stubs, in `stubs/`, so an editor needs no manual step: point the language server at that folder. The files are generated. `beehest init` writes them, and `beehest run`, `beehest round continue`, `beehest round restart` and `beehest serve` replace each file whose bytes differ from the stubs of the running binary, as soon as the command owns the engine and before the engine launches. A hand edit of a stub is lost at the next start. Two builds that share one config folder rewrite the files at each start, and a config folder under version control shows a diff after an upgrade. A command that only joins a running engine, also after it lost the state folder to that engine, or only reads (`status`, `check`, `resume`, `cancel`) writes no stub. If the folder cannot be written, `beehest init` fails, and the engine start prints one line to stderr and goes on. `beehest workflow stubs --out` is unchanged.

A golden copy of the stubs is in `internal/stubgen/testdata`. A test in `internal/cli` runs the command and fails when the output differs from the copy. To update the copy, run `beehest workflow stubs --out internal/stubgen/testdata`. A new builtin or keyword changes the stubs, so it changes the golden copy in the same change.

`make docs-blocks` writes the list of the builtins in the README and [the building blocks page](../building-blocks.md) from the same registry. It takes the group, the order, the sentence of each README row and the need of a forge from `internal/flow/groups.go`. `make test` fails when one of the two documents is old.

## The fields of `facts()`

`facts()` returns the ten fields below. Every other setting of a project lives under `vars`.

| Field | Meaning |
|---|---|
| `base_branch` | The default branch of the repository. |
| `build_host` | The build host of the project. |
| `forge` | The forge adapter. |
| `gate` | The gate command of the project. |
| `gate_steps` | The steps that the gate must run. |
| `repo` | The repository, as `owner/name`. |
| `runners` | The runners that the project allows. |
| `source` | The local checkout of the repository. |
| `tracker` | The tracker adapter. |
| `vars` | The dict of the project settings: the people, the rules, the limits and the settings of a round. |

## The fields of a member of `merge`

A member of the list `members` of `merge`, and of the list `prs` of `hand_off` and of `batch_merge` in `lib/batch.star`, is a `struct`. It is not a keyword, so the table below has no row for its fields.

| Field | Meaning |
|---|---|
| `item` | The item of the pull request. |
| `head` | The head commit that the gate ran on. |
| `closes` | Required. The list of the issue numbers that the pull request must close. Each number is 1 or more, and none repeats. The merge refuses a pull request when the issues that the forge lists as closed by it differ from this list. Write `closes = []` for a pull request that closes none. |

## The functions that serve rounds

The functions in this table serve the rounds of [the remediation example](../../examples/remediation). They hold the choices of that example. Their names, their keywords and the fields that they return can change in any release. The rest of the workflow API is the promise of v0.1.

<!-- contract:rounds -->
| Function |
|---|
| `round_pass` |
| `next_pass` |
| `round_cut` |
| `round_sync` |
| `round_land` |
| `integration_pull` |
| `pr_take` |
| `ci_sweep` |
| `hand_off` |
| `landing_proof` |
<!-- /contract:rounds -->

The list is the group "Rounds" of [the building blocks page](../building-blocks.md). The test `TestExamples_TheFunctionsThatServeRoundsAreInTheirGroup` in `exampletest/` fails when the list and the group differ. It also fails for a builtin that only the round files call and that is in neither the group nor the list of general functions of the test.

## The builtins and keywords

The Change column says how the pair differs from the contract that the five pieces of the API shrink started with. The Use column gives the number of files that use the pair and the first two.

<!-- contract:target -->
| Builtin | Keyword | Change | Use |
|---|---|---|---|
| `agent` | `-` | unchanged | 19: `examples/approvals/workflow.star`, `examples/desk/clerk.star` and 17 more |
| `agent` | `allow_paths` | unchanged | 1: `internal/workflow/lib/review_fix.star` |
| `agent` | `at` | #1805: new, the head that `pr_fetch` returned. The step reads the pull request in a read-only checkout at that commit | 3: `examples/remediation/workflow.star`, `internal/workflow/lib/handoff.star` and 1 more |
| `agent` | `data` | #693: new, a dict that the engine writes to the data file that the prompt names as `data_file` | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/review_fix.star` |
| `agent` | `edits` | #497: also picks the review queue | 16: `examples/approvals/workflow.star`, `examples/desk/clerk.star` and 14 more |
| `agent` | `fallback` | #1718: new, a dict `{"model", "runner", "free": True}` that the step runs on while its usage window is spent | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/review_fix.star` |
| `agent` | `idle_timeout` | unchanged | 4: `examples/remediation/workflow.star`, `examples/swarm/workflow.star` and 2 more |
| `agent` | `inputs` | unchanged | 19: `examples/approvals/workflow.star`, `examples/desk/clerk.star` and 17 more |
| `agent` | `label` | #497: new, a free text for the ledger and the status line | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/review_fix.star` |
| `agent` | `max_budget_usd` | unchanged | 1: `examples/swarm/workflow.star` |
| `agent` | `max_context_percent` | #873: new, the share of the context window in percent at which the step stops with the stop `context` | 3: `examples/remediation/workflow.star`, `examples/swarm/workflow.star` and 1 more |
| `agent` | `model` | unchanged | 18: `examples/approvals/workflow.star`, `examples/desk/clerk.star` and 16 more |
| `agent` | `name` | unchanged | 19: `examples/approvals/workflow.star`, `examples/desk/clerk.star` and 17 more |
| `agent` | `output_tries` | unchanged | 4: `examples/local-model-cli/workflow.star`, `examples/remediation/workflow.star` and 2 more |
| `agent` | `output_check` | #2230: new, a function that checks the outputs of the step, so a wrong form is corrected within the tries | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/review_fix.star` |
| `agent` | `outputs` | #439: a dict of JSON Schemas is new | 14: `examples/approvals/workflow.star`, `examples/desk/clerk.star` and 12 more |
| `agent` | `pin` | unchanged | 5: `examples/local-model-cli/workflow.star`, `examples/local/workflow.star` and 3 more |
| `agent` | `prompt` | unchanged | 19: `examples/approvals/workflow.star`, `examples/desk/clerk.star` and 17 more |
| `agent` | `resume` | unchanged | 3: `examples/remediation/workflow.star`, `internal/workflow/lib/handoff.star` and 1 more |
| `agent` | `runner` | unchanged | 5: `examples/local-model-cli/workflow.star`, `examples/local/workflow.star` and 3 more |
| `agent` | `sandbox` | unchanged | 12: `examples/approvals/workflow.star`, `examples/desk/clerk.star` and 10 more |
| `agent` | `skill` | #787: new, the skill that the agent CLI loads before the first turn of the model | 1: `examples/remediation/workflow.star` |
| `agent` | `sole_output` | #1895: new, the declared output that may stand alone: when it holds a text, the agent may leave out the others | 1: `examples/remediation/workflow.star` |
| `agent` | `subagents` | #1762: new, true lets the agent start subagents, which no step may do by default | 1: `examples/research/workflow.star` |
| `agent` | `timeout` | unchanged | 6: `examples/approvals/workflow.star`, `examples/desk/clerk.star` and 4 more |
| `agent` | `timeout_as_stop` | #1440: new, true gives a run that `timeout` or `idle_timeout` ended as a result with the stop `timeout` | 1: `internal/workflow/lib/handoff.star` |
| `base_tip` | `-` | #503: new, reads the tip commit of a base on the forge and its tree | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/batch.star` |
| `base_tip` | `base` | #503: new | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/batch.star` |
| `base_tip` | `members` | #1800: new, the items of a batch. The call returns in `refused` each one that another account wrote | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/batch.star` |
| `base_tip` | `name` | #503: new | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/batch.star` |
| `cancel` | `-` | #593: new, cancels one run that spawn returned, with its children | 2: `examples/planner/workflow.star`, `examples/supervisor/workflow.star` |
| `cancel` | `name` | #593: new | 2: `examples/planner/workflow.star`, `examples/supervisor/workflow.star` |
| `cancel` | `run` | #593: new | 2: `examples/planner/workflow.star`, `examples/supervisor/workflow.star` |
| `ci_sweep` | `-` | #1712: new, cancels the Actions runs of a lane branch and runs Actions once on the integration branch, for a project that sets `vars.ci_once` | 1: `examples/remediation/workflow.star` |
| `ci_sweep` | `branch` | #1712: new | 1: `examples/remediation/workflow.star` |
| `ci_sweep` | `gate_green` | #1712: new | 1: `examples/remediation/workflow.star` |
| `ci_sweep` | `kind` | #1712: new | 1: `examples/remediation/workflow.star` |
| `ci_sweep` | `name` | #1712: new | 1: `examples/remediation/workflow.star` |
| `ci_sweep` | `tip` | #1712: new | 1: `examples/remediation/workflow.star` |
| `closing_references` | `-` | #586: new, reads the issues that the pull request of the item closes | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/review_fix.star` |
| `closing_references` | `text` | #586: new | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/review_fix.star` |
| `command` | `-` | unchanged | 24: `examples/approvals/audit.star`, `examples/approvals/workflow.star` and 22 more |
| `command` | `at` | #1814: new, the head that `pr_fetch` returned. The program runs in a checkout of the pull request at that commit | 4: `examples/remediation/workflow.star`, `internal/workflow/lib/batch.star` and 2 more |
| `command` | `backoff` | #594: new, the wait before the first retry, which doubles before each later retry | 3: `examples/local/workflow.star`, `examples/research-desk/workflow.star` and 1 more |
| `command` | `env` | unchanged | 4: `examples/research-desk/workflow.star`, `examples/research/workflow.star` and 2 more |
| `command` | `failure` | #753: new, `"return"` gives an error of the step as the field `error` of the result, with `rc` -1 | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/survival.star` |
| `command` | `host` | unchanged | 1: `examples/remediation/workflow.star` |
| `command` | `max_new_processes` | unchanged | 1: `examples/maintenance/bump.star` |
| `command` | `name` | unchanged | 24: `examples/approvals/audit.star`, `examples/approvals/workflow.star` and 22 more |
| `command` | `retries` | #594: new, a try that fails starts again, up to 10 times; the result has `attempts` | 3: `examples/local/workflow.star`, `examples/research-desk/workflow.star` and 1 more |
| `command` | `run` | unchanged | 24: `examples/approvals/audit.star`, `examples/approvals/workflow.star` and 22 more |
| `command` | `sandbox` | #381: new, runs the program under the enforcer of the gate | 1: `examples/planner/workflow.star` |
| `command` | `slots` | unchanged | 1: `examples/remediation/workflow.star` |
| `command` | `stdin` | unchanged | 9: `examples/approvals/workflow.star`, `examples/desk/clerk.star` and 7 more |
| `command` | `stop_on_rc` | unchanged | 2: `examples/remediation/workflow.star`, `examples/research/workflow.star` |
| `command` | `timeout` | unchanged | 7: `examples/approvals/audit.star`, `examples/approvals/workflow.star` and 5 more |
| `earlier_calls` | `-` | unchanged | 1: `internal/workflow/lib/review_fix.star` |
| `earlier_calls` | `call` | unchanged | 1: `internal/workflow/lib/review_fix.star` |
| `earlier_calls` | `name` | unchanged | 1: `internal/workflow/lib/review_fix.star` |
| `earlier_reads` | `-` | #500: new, returns the recorded results of the earlier steps of one kind and name, newest run first | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/scope.star` |
| `earlier_reads` | `item` | #500: new | 1: `internal/workflow/lib/scope.star` |
| `earlier_reads` | `kind` | #500: new | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/scope.star` |
| `earlier_reads` | `name` | #500: new | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/scope.star` |
| `earlier_reads` | `own_run` | #500: new | 1: `internal/workflow/lib/scope.star` |
| `env` | `-` | unchanged | 21: `examples/approvals/audit.star`, `examples/approvals/policy.star` and 19 more |
| `env` | `default` | unchanged | 14: `examples/approvals/policy.star`, `examples/desk/eval.star` and 12 more |
| `env` | `name` | unchanged | 21: `examples/approvals/audit.star`, `examples/approvals/policy.star` and 19 more |
| `facts` | `-` | unchanged | 7: `examples/local-model-cli/workflow.star`, `examples/local/workflow.star` and 5 more |
| `first_of` | `-` | #591: new, waits for the first of a run that ended, a message and a timeout | 4: `examples/planner/workflow.star`, `examples/queue/workflow.star` and 2 more |
| `first_of` | `name` | #591: new | 4: `examples/planner/workflow.star`, `examples/queue/workflow.star` and 2 more |
| `first_of` | `runs` | #591: new | 4: `examples/planner/workflow.star`, `examples/queue/workflow.star` and 2 more |
| `first_of` | `timeout` | #591: new | 2: `examples/planner/workflow.star`, `examples/remediation/workflow.star` |
| `first_of` | `topics` | #591: new | 1: `examples/planner/workflow.star` |
| `forbidden_patterns` | `-` | #1855: new, gives the positions of the `forbid_text` patterns that a line of a text matches, before a step posts it | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/batch.star` |
| `forbidden_patterns` | `forbid_text` | #1855: new | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/batch.star` |
| `forbidden_patterns` | `text` | #1855: new | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/batch.star` |
| `gate` | `-` | unchanged | 9: `examples/local-model-cli/workflow.star`, `examples/local/workflow.star` and 7 more |
| `gate` | `at` | #1814: new, the head that `pr_fetch` returned. The gate tests that commit and reports it | 2: `internal/workflow/lib/batch.star`, `internal/workflow/lib/review_fix.star` |
| `gate` | `base` | unchanged | 1: `internal/workflow/lib/review_fix.star` |
| `gate` | `head` | unchanged | 1: `examples/remediation/workflow.star` |
| `gate` | `host` | unchanged | 1: `examples/remediation/workflow.star` |
| `gate` | `name` | unchanged | 9: `examples/local-model-cli/workflow.star`, `examples/local/workflow.star` and 7 more |
| `gate` | `pin_base` | unchanged | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/batch.star` |
| `gate` | `run` | unchanged | 3: `examples/remediation/workflow.star`, `examples/research-desk/workflow.star` and 1 more |
| `gate` | `timeout` | unchanged | 1: `examples/remediation/workflow.star` |
| `gather` | `-` | unchanged | 8: `examples/desk/eval.star`, `examples/desk/workflow.star` and 6 more |
| `gather` | `fail` | unchanged | 6: `examples/desk/eval.star`, `examples/desk/workflow.star` and 4 more |
| `gather` | `name` | unchanged | 8: `examples/desk/eval.star`, `examples/desk/workflow.star` and 6 more |
| `gather` | `on_timeout` | #593: new, `cancel` or `return` for the runs still open at the deadline | 1: `examples/planner/workflow.star` |
| `gather` | `runs` | unchanged | 8: `examples/desk/eval.star`, `examples/desk/workflow.star` and 6 more |
| `gather` | `timeout` | #593: new, the deadline of the group | 1: `examples/planner/workflow.star` |
| `hand_off` | `-` | #503: new, marks the pull requests ready and waits for the owner to merge them. It is the hand-off of `merge` with its own name | 1: `examples/remediation/workflow.star` |
| `hand_off` | `base` | #503: new | 1: `examples/remediation/workflow.star` |
| `hand_off` | `forbid_text` | #1763: new, the patterns that no body and no commit message may match | 1: `examples/remediation/workflow.star` |
| `hand_off` | `hold` | #1763: new, the label that holds a pull request | 1: `examples/remediation/workflow.star` |
| `hand_off` | `name` | #503: new | 1: `examples/remediation/workflow.star` |
| `hand_off` | `own` | #1763: new and required, the logins and the addresses of the owner | 1: `examples/remediation/workflow.star` |
| `hand_off` | `prs` | #503: new | 1: `examples/remediation/workflow.star` |
| `hand_off` | `repo` | #503: new | 1: `examples/remediation/workflow.star` |
| `host_teardown` | `-` | unchanged | 1: `examples/remediation/workflow.star` |
| `host_teardown` | `host` | unchanged | 1: `examples/remediation/workflow.star` |
| `host_teardown` | `name` | unchanged | 1: `examples/remediation/workflow.star` |
| `host_up` | `-` | unchanged | 1: `examples/remediation/workflow.star` |
| `host_up` | `host` | unchanged | 1: `examples/remediation/workflow.star` |
| `host_up` | `name` | unchanged | 1: `examples/remediation/workflow.star` |
| `integration_pull` | `-` | #381: new, the engine finds or opens the integration pull request and writes its body, as the writer; #1182: a round branch with no commit that the trunk lacks opens none and returns number 0 with state `EMPTY` | 1: `examples/remediation/workflow.star` |
| `integration_pull` | `base` | #381: new | 1: `examples/remediation/workflow.star` |
| `integration_pull` | `failure` | #1703: new, `"return"` gives a write that the forge refuses as the field `error` of the result, with `number` 0 | 1: `examples/remediation/workflow.star` |
| `integration_pull` | `forbid_text` | #1981: new, the patterns that no title in the body may match | 1: `examples/remediation/workflow.star` |
| `integration_pull` | `into` | #381: new | 1: `examples/remediation/workflow.star` |
| `integration_pull` | `name` | #381: new | 1: `examples/remediation/workflow.star` |
| `integration_pull` | `pr` | #381: new; #383: 0 in a round item takes the pull request that the round recorded | 1: `examples/remediation/workflow.star` |
| `integration_pull` | `title` | #1265: new, the text of the title with the placeholder `{count}`, the number of item pull requests merged into the round branch; each run writes the title again, and no text leaves the title as it is; any other placeholder is refused | 1: `examples/remediation/workflow.star` |
| `issue_assignees` | `-` | #499: new, returns the logins that hold an issue, on the repository of the link | 1: `internal/workflow/lib/claims.star` |
| `issue_assignees` | `name` | #499: new | 1: `internal/workflow/lib/claims.star` |
| `issue_assignees` | `number` | #499: new | 1: `internal/workflow/lib/claims.star` |
| `issue_assignees` | `repo` | #499: new | 1: `internal/workflow/lib/claims.star` |
| `issue_edit` | `-` | #1516: new, adds and removes labels and sets the milestone of an issue or a pull request by its forge number | 1: `internal/workflow/lib/pull.star` |
| `issue_edit` | `add` | #1516: new, the label names to put on | 1: `internal/workflow/lib/pull.star` |
| `issue_edit` | `copy_from` | #1516: new, the number of an issue whose labels are added and whose milestone is set | 1: `internal/workflow/lib/pull.star` |
| `issue_edit` | `failure` | #1516: new, `"return"` gives an edit that fails as the field `error` of the result | 1: `internal/workflow/lib/pull.star` |
| `issue_edit` | `forbid_text` | #1516: new | 1: `internal/workflow/lib/pull.star` |
| `issue_edit` | `milestone` | #1516: new, the title of the milestone to set | 1: `internal/workflow/lib/pull.star` |
| `issue_edit` | `name` | #1516: new | 1: `internal/workflow/lib/pull.star` |
| `issue_edit` | `number` | #1516: new, the forge number of the target, the open pull request of the item when left out | 1: `internal/workflow/lib/pull.star` |
| `issue_edit` | `remove` | #1516: new, the label names to take off | 1: `internal/workflow/lib/pull.star` |
| `issue_state` | `-` | #503: new, reads the state of an issue, OPEN or CLOSED | 1: `internal/workflow/lib/batch.star` |
| `issue_state` | `name` | #503: new | 1: `internal/workflow/lib/batch.star` |
| `issue_state` | `number` | #503: new | 1: `internal/workflow/lib/batch.star` |
| `item_comment` | `-` | unchanged | 15: `examples/approvals/audit.star`, `examples/approvals/workflow.star` and 13 more |
| `item_comment` | `forbid_text` | unchanged | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/hold.star` |
| `item_comment` | `id` | unchanged | 15: `examples/approvals/audit.star`, `examples/approvals/workflow.star` and 13 more |
| `item_comment` | `key` | unchanged | 15: `examples/approvals/audit.star`, `examples/approvals/workflow.star` and 13 more |
| `item_comment` | `name` | unchanged | 15: `examples/approvals/audit.star`, `examples/approvals/workflow.star` and 13 more |
| `item_comment` | `text` | unchanged | 15: `examples/approvals/audit.star`, `examples/approvals/workflow.star` and 13 more |
| `item_create` | `-` | unchanged | 8: `examples/desk/eval.star`, `examples/desk/workflow.star` and 6 more |
| `item_create` | `assignee` | unchanged | 1: `examples/ticket-pipeline/backfill.star` |
| `item_create` | `body` | unchanged | 8: `examples/desk/eval.star`, `examples/desk/workflow.star` and 6 more |
| `item_create` | `failure` | #1855: new, `"return"` gives a refused write or a refused text as the field `error` of the result | 1: `examples/remediation/workflow.star` |
| `item_create` | `forbid_text` | unchanged | 1: `examples/remediation/workflow.star` |
| `item_create` | `key` | unchanged | 8: `examples/desk/eval.star`, `examples/desk/workflow.star` and 6 more |
| `item_create` | `name` | unchanged | 8: `examples/desk/eval.star`, `examples/desk/workflow.star` and 6 more |
| `item_create` | `operator` | unchanged | 1: `examples/remediation/workflow.star` |
| `item_create` | `parent` | unchanged | 7: `examples/desk/eval.star`, `examples/desk/workflow.star` and 5 more |
| `item_create` | `severity` | unchanged | 1: `examples/remediation/workflow.star` |
| `item_create` | `shared` | unchanged | 1: `examples/remediation/workflow.star` |
| `item_create` | `title` | unchanged | 8: `examples/desk/eval.star`, `examples/desk/workflow.star` and 6 more |
| `item_list` | `-` | #498: new, reads the open items of the project, with one tracker label | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/queue.star` |
| `item_list` | `label` | #498: new | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/queue.star` |
| `item_list` | `name` | #498: new | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/queue.star` |
| `item_read` | `-` | unchanged | 1: `examples/remediation/workflow.star` |
| `item_read` | `name` | unchanged | 1: `examples/remediation/workflow.star` |
| `item_read` | `of` | unchanged | 1: `examples/remediation/workflow.star` |
| `item_status` | `-` | unchanged | 14: `examples/approvals/audit.star`, `examples/approvals/workflow.star` and 12 more |
| `item_status` | `id` | unchanged | 14: `examples/approvals/audit.star`, `examples/approvals/workflow.star` and 12 more |
| `item_status` | `name` | unchanged | 14: `examples/approvals/audit.star`, `examples/approvals/workflow.star` and 12 more |
| `item_status` | `status` | unchanged | 14: `examples/approvals/audit.star`, `examples/approvals/workflow.star` and 12 more |
| `item_stop` | `-` | #499: new, records a stop of the item in the result of the run | 3: `examples/remediation/workflow.star`, `internal/workflow/lib/claims.star` and 1 more |
| `item_stop` | `code` | #499: new | 3: `examples/remediation/workflow.star`, `internal/workflow/lib/claims.star` and 1 more |
| `item_stop` | `id` | #499: new | 1: `internal/workflow/lib/claims.star` |
| `item_stop` | `name` | #499: new | 3: `examples/remediation/workflow.star`, `internal/workflow/lib/claims.star` and 1 more |
| `item_stop` | `reason` | #499: new | 3: `examples/remediation/workflow.star`, `internal/workflow/lib/claims.star` and 1 more |
| `item_stop` | `step` | #499: new | 3: `examples/remediation/workflow.star`, `internal/workflow/lib/claims.star` and 1 more |
| `json` | `-` | unchanged | 16: `examples/approvals/workflow.star`, `examples/desk/clerk.star` and 14 more |
| `keep_issues` | `-` | #500: new, reads the issues of an owner line in the form `keep #N[, owner/repo#N ...]`, the form that the merge reads to trust `kept` | 1: `internal/workflow/lib/scope.star` |
| `keep_issues` | `text` | #500: new | 1: `internal/workflow/lib/scope.star` |
| `landing_proof` | `-` | #503: new, lists each landed member that the forge cannot show on the base, merged or on the vehicle commit | 1: `internal/workflow/lib/batch.star` |
| `landing_proof` | `base` | #503: new | 1: `internal/workflow/lib/batch.star` |
| `landing_proof` | `end` | #503: new | 1: `internal/workflow/lib/batch.star` |
| `landing_proof` | `landed` | #503: new | 1: `internal/workflow/lib/batch.star` |
| `landing_proof` | `name` | #503: new | 1: `internal/workflow/lib/batch.star` |
| `landing_proof` | `start` | #503: new | 1: `internal/workflow/lib/batch.star` |
| `lease_release` | `-` | #1523: new, frees a named lease that the run holds | 1: `examples/lease/workflow.star` |
| `lease_release` | `lease` | #1523: new | 1: `examples/lease/workflow.star` |
| `lease_release` | `name` | #1523: new | 1: `examples/lease/workflow.star` |
| `lease_take` | `-` | #1523: new, takes a named lease of the project and holds it across steps | 1: `examples/lease/workflow.star` |
| `lease_take` | `lease` | #1523: new | 1: `examples/lease/workflow.star` |
| `lease_take` | `name` | #1523: new | 1: `examples/lease/workflow.star` |
| `lease_take` | `timeout` | #1523: new | 1: `examples/lease/workflow.star` |
| `merge` | `-` | #503: merges one gated union; the batch is `batch_merge` of `lib/batch.star` | 1: `internal/workflow/lib/batch.star` |
| `merge` | `base` | #585: from `batch_merge` | 1: `internal/workflow/lib/batch.star` |
| `merge` | `forbid_text` | #585: from `batch_merge` | 1: `internal/workflow/lib/batch.star` |
| `merge` | `gate` | #503: new, the result of a gate call of this run on the union of the members. The engine folds the member heads on the base tip and merges nothing when the fold is not the tree of that gate | 1: `internal/workflow/lib/batch.star` |
| `merge` | `hold` | #585: from `batch_merge` | 1: `internal/workflow/lib/batch.star` |
| `merge` | `members` | #503: new, the members of one union in landing order | 1: `internal/workflow/lib/batch.star` |
| `merge` | `name` | #585: from `batch_merge` | 1: `internal/workflow/lib/batch.star` |
| `merge` | `own` | #585: from `batch_merge` | 1: `internal/workflow/lib/batch.star` |
| `merge` | `repo` | #585: from `batch_merge` | 1: `internal/workflow/lib/batch.star` |
| `next_pass` | `-` | #383: new, records the next pass of the round with the loop state that it carries; the engine starts it under its fixed id when the run ends | 2: `examples/remediation/workflow.star`, `examples/round-passes/workflow.star` |
| `next_pass` | `acked` | #383: new | 2: `examples/remediation/workflow.star`, `examples/round-passes/workflow.star` |
| `next_pass` | `held` | #383: new | 2: `examples/remediation/workflow.star`, `examples/round-passes/workflow.star` |
| `next_pass` | `name` | #383: new | 2: `examples/remediation/workflow.star`, `examples/round-passes/workflow.star` |
| `next_pass` | `posted` | #383: new | 2: `examples/remediation/workflow.star`, `examples/round-passes/workflow.star` |
| `next_pass` | `seen` | #383: new | 2: `examples/remediation/workflow.star`, `examples/round-passes/workflow.star` |
| `now` | `-` | unchanged | 2: `examples/remediation/workflow.star`, `examples/swarm/workflow.star` |
| `paths_outside` | `-` | #586: new, lists the changed paths outside an allowed set | 1: `internal/workflow/lib/review_fix.star` |
| `paths_outside` | `allow` | #586: new | 1: `internal/workflow/lib/review_fix.star` |
| `paths_outside` | `paths` | #586: new | 1: `internal/workflow/lib/review_fix.star` |
| `patched` | `-` | #933: new, true for a run that has not passed the call and false for a run that has, so a change before the reached step of an open run replays | 6: `examples/local/workflow.star`, `examples/maintenance/bump.star` and 4 more |
| `patched` | `name` | #933: new | 2: `examples/local/workflow.star`, `examples/remediation/workflow.star` |
| `pr_closing` | `-` | #500: new, reads the issues that the pull request of an item closes | 2: `internal/workflow/lib/batch.star`, `internal/workflow/lib/scope.star` |
| `pr_closing` | `item` | #500: new | 1: `internal/workflow/lib/scope.star` |
| `pr_closing` | `name` | #500: new | 2: `internal/workflow/lib/batch.star`, `internal/workflow/lib/scope.star` |
| `pr_closing` | `pr` | #503: new, reads the pull request with this number in place of the pull request of an item | 1: `internal/workflow/lib/batch.star` |
| `pr_comment` | `-` | unchanged | 1: `examples/remediation/workflow.star` |
| `pr_comment` | `failure` | #32: new, `"return"` gives a post that fails as the field `error` of the result, with `number` 0 | 1: `examples/remediation/workflow.star` |
| `pr_comment` | `forbid_text` | unchanged | 1: `examples/remediation/workflow.star` |
| `pr_comment` | `key` | unchanged | 1: `examples/remediation/workflow.star` |
| `pr_comment` | `name` | unchanged | 1: `examples/remediation/workflow.star` |
| `pr_comment` | `pr` | #32: new, comments on the pull request with this number in place of the pull request of the item | 1: `examples/remediation/workflow.star` |
| `pr_comment` | `text` | unchanged | 1: `examples/remediation/workflow.star` |
| `pr_checks` | `-` | #1526: new, reads the checks and the commit statuses of the head of a pull request and folds them to `success`, `failure` or `pending` | 1: `internal/workflow/lib/pull.star` |
| `pr_checks` | `name` | #1526: new | 1: `internal/workflow/lib/pull.star` |
| `pr_checks` | `pr` | #1526: new, reads the pull request with this number in place of the pull request of the item | 1: `internal/workflow/lib/pull.star` |
| `pr_checks` | `require` | #1526: new, the check names that must be present | 1: `internal/workflow/lib/pull.star` |
| `pr_edit` | `-` | #1517: new, replaces the title and the body of the open pull request of the item | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/pull.star` |
| `pr_edit` | `body` | #1517: new, the new body, written as given | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/pull.star` |
| `pr_edit` | `expect_body` | #1517: new, the body that the workflow read, refused when the forge has another body | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/pull.star` |
| `pr_edit` | `expect_title` | #1517: new, the title that the workflow read, refused when the forge has another title | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/pull.star` |
| `pr_edit` | `failure` | #1517: new, `"return"` gives an edit that fails as the field `error` of the result | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/pull.star` |
| `pr_edit` | `forbid_text` | #1517: new | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/pull.star` |
| `pr_edit` | `name` | #1517: new | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/pull.star` |
| `pr_edit` | `title` | #1517: new, the new title | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/pull.star` |
| `pr_feedback` | `-` | #1518: new, reads the review threads of a pull request with every comment, and its reviews | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/threads.star` |
| `pr_feedback` | `authors` | #1518: new, keeps the threads whose first comment a listed login wrote | 1: `internal/workflow/lib/threads.star` |
| `pr_feedback` | `bots` | #1518: new, false drops the threads that a bot began | 1: `internal/workflow/lib/threads.star` |
| `pr_feedback` | `name` | #1518: new | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/threads.star` |
| `pr_feedback` | `pr` | #1518: new, reads the pull request with this number in place of the pull request of the item | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/threads.star` |
| `pr_feedback` | `state` | #1518: new, `unresolved`, `resolved` or `all` | 1: `internal/workflow/lib/threads.star` |
| `pr_fetch` | `-` | #1688: new, the engine fetches the head of a pull request with the hooks off | 1: `examples/remediation/workflow.star` |
| `pr_fetch` | `name` | #1688: new | 1: `examples/remediation/workflow.star` |
| `pr_fetch` | `pr` | #1688: new, the number of the pull request whose head the call fetches | 1: `examples/remediation/workflow.star` |
| `pr_history` | `-` | #700: new, the pull requests of the item in every state, with the closing comment of each closed or merged one | 1: `examples/remediation/workflow.star` |
| `pr_history` | `item` | #501: new, reads the pull requests of another item, such as the parent | 1: `examples/remediation/workflow.star` |
| `pr_history` | `name` | #700: new | 1: `examples/remediation/workflow.star` |
| `pr_list` | `-` | #498: new, reads the open pull requests of the project, on one base | 1: `internal/workflow/lib/queue.star` |
| `pr_list` | `base` | #498: new | 1: `internal/workflow/lib/queue.star` |
| `pr_list` | `name` | #498: new | 1: `internal/workflow/lib/queue.star` |
| `pr_merged` | `-` | #1401: new, reads the pull requests merged into one base, each with the issues that its closing keywords name | 1: `internal/workflow/lib/queue.star` |
| `pr_merged` | `base` | #1401: new | 1: `internal/workflow/lib/queue.star` |
| `pr_merged` | `name` | #1401: new | 1: `internal/workflow/lib/queue.star` |
| `pr_open` | `-` | unchanged | 3: `examples/opencode-local/workflow.star`, `examples/queue/workflow.star` and 1 more |
| `pr_open` | `base` | unchanged | 3: `examples/opencode-local/workflow.star`, `examples/queue/workflow.star` and 1 more |
| `pr_open` | `body` | unchanged | 3: `examples/opencode-local/workflow.star`, `examples/queue/workflow.star` and 1 more |
| `pr_open` | `forbid_text` | unchanged | 1: `examples/remediation/workflow.star` |
| `pr_open` | `name` | unchanged | 3: `examples/opencode-local/workflow.star`, `examples/queue/workflow.star` and 1 more |
| `pr_open` | `parent` | unchanged | 1: `examples/remediation/workflow.star` |
| `pr_open` | `title` | unchanged | 3: `examples/opencode-local/workflow.star`, `examples/queue/workflow.star` and 1 more |
| `remote_branch` | `-` | #1979: new, reads the branch of an item on the remote and whether a new run starts with its commits | 1: `internal/workflow/lib/claims.star` |
| `remote_branch` | `id` | #1979: new | 1: `internal/workflow/lib/claims.star` |
| `remote_branch` | `name` | #1979: new | 1: `internal/workflow/lib/claims.star` |
| `pr_read` | `-` | #499: new, returns the facts of the pull request of an item: state, draft flag, labels, author, assignees, reviewers and linked issues | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/claims.star` |
| `pr_read` | `id` | #499: new | 1: `internal/workflow/lib/claims.star` |
| `pr_read` | `name` | #499: new | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/claims.star` |
| `pr_review` | `-` | #415: new, posts a review on a pull request at the head that the workflow read | 1: `examples/remediation/workflow.star` |
| `pr_review` | `event` | #415: new | 1: `examples/remediation/workflow.star` |
| `pr_review` | `failure` | #415: new | 1: `examples/remediation/workflow.star` |
| `pr_review` | `forbid_text` | #415: new | 1: `examples/remediation/workflow.star` |
| `pr_review` | `head` | #415: new | 1: `examples/remediation/workflow.star` |
| `pr_review` | `key` | #415: new | 1: `examples/remediation/workflow.star` |
| `pr_review` | `name` | #415: new | 1: `examples/remediation/workflow.star` |
| `pr_review` | `pr` | #415: new | 1: `examples/remediation/workflow.star` |
| `pr_review` | `text` | #415: new | 1: `examples/remediation/workflow.star` |
| `pr_state` | `-` | unchanged | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/queue.star` |
| `pr_state` | `name` | unchanged | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/queue.star` |
| `pr_state` | `pr` | unchanged | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/queue.star` |
| `pr_take` | `-` | #381: new, the engine posts the notice for a pull request of somebody else, or takes it, as the writer | 1: `examples/remediation/workflow.star` |
| `pr_take` | `grace` | #381: new | 1: `examples/remediation/workflow.star` |
| `pr_take` | `idle` | #381: new | 1: `examples/remediation/workflow.star` |
| `pr_take` | `me` | #381: new | 1: `examples/remediation/workflow.star` |
| `pr_take` | `name` | #381: new | 1: `examples/remediation/workflow.star` |
| `pr_take` | `pr` | #381: new | 1: `examples/remediation/workflow.star` |
| `pr_take` | `step` | #381: new, `apply` posts the notice and `take` takes the pull request | 1: `examples/remediation/workflow.star` |
| `pr_thread_resolve` | `-` | #1518: new, resolves one review thread of a pull request | 1: `internal/workflow/lib/threads.star` |
| `pr_thread_resolve` | `failure` | #1518: new, `"return"` gives a resolve that fails as the field `error` of the result | 1: `internal/workflow/lib/threads.star` |
| `pr_thread_resolve` | `name` | #1518: new | 1: `internal/workflow/lib/threads.star` |
| `pr_thread_resolve` | `pr` | #1518: new, resolves a thread of the pull request with this number in place of the pull request of the item | 1: `internal/workflow/lib/threads.star` |
| `pr_thread_resolve` | `thread` | #1518: new, the id of a thread that pr_feedback gave | 1: `internal/workflow/lib/threads.star` |
| `preflight` | `-` | unchanged | 3: `examples/queue/workflow.star`, `examples/remediation/workflow.star` and 1 more |
| `preflight` | `base` | unchanged | 2: `examples/queue/workflow.star`, `examples/remediation/workflow.star` |
| `preflight` | `head` | unchanged | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/review_fix.star` |
| `preflight` | `id` | unchanged | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/review_fix.star` |
| `preflight` | `name` | unchanged | 3: `examples/queue/workflow.star`, `examples/remediation/workflow.star` and 1 more |
| `preflight` | `stacked_on` | #2105: new, the branch of the open parent of a stacked pull request, which the pull request may target too | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/review_fix.star` |
| `progress` | `-` | #589: new, reads what each child run published under a key, and does not wait | 1: `examples/planner/workflow.star` |
| `progress` | `key` | #589: new | 1: `examples/planner/workflow.star` |
| `progress` | `name` | #589: new | 1: `examples/planner/workflow.star` |
| `progress` | `runs` | #589: new | 1: `examples/planner/workflow.star` |
| `publish` | `-` | #589: new, sets the value of a key of this run for a parent to read | 2: `examples/planner/workflow.star`, `examples/remediation/workflow.star` |
| `publish` | `key` | #589: new | 2: `examples/planner/workflow.star`, `examples/remediation/workflow.star` |
| `publish` | `name` | #589: new | 2: `examples/planner/workflow.star`, `examples/remediation/workflow.star` |
| `publish` | `value` | #589: new | 2: `examples/planner/workflow.star`, `examples/remediation/workflow.star` |
| `push` | `-` | #697: new, the engine pushes the head of a step to a branch with a lease | 6: `examples/local-model-cli/workflow.star`, `examples/local/workflow.star` and 4 more |
| `push` | `branch` | #697: new | 6: `examples/local-model-cli/workflow.star`, `examples/local/workflow.star` and 4 more |
| `push` | `expect` | #697: new | 6: `examples/local-model-cli/workflow.star`, `examples/local/workflow.star` and 4 more |
| `push` | `head` | #697: new | 6: `examples/local-model-cli/workflow.star`, `examples/local/workflow.star` and 4 more |
| `push` | `name` | #697: new | 6: `examples/local-model-cli/workflow.star`, `examples/local/workflow.star` and 4 more |
| `push_tag` | `-` | #1525: new, the engine pushes a lightweight tag at the head of a step and never moves a tag | 1: `examples/release-tag/workflow.star` |
| `push_tag` | `head` | #1525: new | 1: `examples/release-tag/workflow.star` |
| `push_tag` | `name` | #1525: new | 1: `examples/release-tag/workflow.star` |
| `push_tag` | `tag` | #1525: new | 1: `examples/release-tag/workflow.star` |
| `recv` | `-` | #588: new, waits for the next message of a topic on the inbox of the run | 2: `examples/merge-order/waiting.star`, `examples/review-loop/workflow.star` |
| `recv` | `name` | #588: new | 2: `examples/merge-order/waiting.star`, `examples/review-loop/workflow.star` |
| `recv` | `timeout` | #588: new, required | 2: `examples/merge-order/waiting.star`, `examples/review-loop/workflow.star` |
| `recv` | `topic` | #588: new | 2: `examples/merge-order/waiting.star`, `examples/review-loop/workflow.star` |
| `round_cut` | `-` | #381: new, the engine cuts the next round branch as the writer and moves the open pull requests to it | 1: `examples/remediation/workflow.star` |
| `round_cut` | `name` | #381: new | 1: `examples/remediation/workflow.star` |
| `round_cut` | `new` | #381: new | 1: `examples/remediation/workflow.star` |
| `round_cut` | `old` | #381: new | 1: `examples/remediation/workflow.star` |
| `round_cut` | `pr` | #381: new | 1: `examples/remediation/workflow.star` |
| `round_cut` | `trunk` | #381: new | 1: `examples/remediation/workflow.star` |
| `round_land` | `-` | #381: new, the engine lands the sync pull request pinned to the gated head, as the writer | 1: `examples/remediation/workflow.star` |
| `round_land` | `base_tip` | #381: new | 1: `examples/remediation/workflow.star` |
| `round_land` | `gate` | #381: new, the gate of this run that passed on the head; posts `beehest/gate` there | 1: `examples/remediation/workflow.star` |
| `round_land` | `head` | #381: new | 1: `examples/remediation/workflow.star` |
| `round_land` | `name` | #381: new | 1: `examples/remediation/workflow.star` |
| `round_land` | `pr` | #381: new | 1: `examples/remediation/workflow.star` |
| `round_pass` | `-` | #383: new, reads the round, the pass number, the carried loop state and the open runs of the round | 2: `examples/remediation/workflow.star`, `examples/round-passes/workflow.star` |
| `round_pass` | `name` | #383: new | 2: `examples/remediation/workflow.star`, `examples/round-passes/workflow.star` |
| `round_sync` | `-` | #381: new, the engine merges the trunk into the round branch through a sync branch, as the writer | 1: `examples/remediation/workflow.star` |
| `round_sync` | `base` | #381: new | 1: `examples/remediation/workflow.star` |
| `round_sync` | `name` | #381: new | 1: `examples/remediation/workflow.star` |
| `round_sync` | `trunk` | #381: new | 1: `examples/remediation/workflow.star` |
| `sandbox` | `-` | unchanged | 12: `examples/approvals/workflow.star`, `examples/desk/clerk.star` and 10 more |
| `sandbox` | `network` | unchanged | 1: `examples/swarm/workflow.star` |
| `run_read` | `-` | #498: new, reads the free slots and the last run of each listed item | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/queue.star` |
| `run_read` | `items` | #498: new | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/queue.star` |
| `run_read` | `name` | #498: new | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/queue.star` |
| `send` | `-` | #588: new, puts a message on the inbox of the parent run, of a child run or of the open run of an item of the project | 2: `examples/merge-order/dependency.star`, `examples/review-loop/workflow.star` |
| `send` | `name` | #588: new | 2: `examples/merge-order/dependency.star`, `examples/review-loop/workflow.star` |
| `send` | `to` | #854: `"item:<id>"` added to `"parent"` and a run that `spawn` returned | 2: `examples/merge-order/dependency.star`, `examples/review-loop/workflow.star` |
| `send` | `topic` | #588: new | 2: `examples/merge-order/dependency.star`, `examples/review-loop/workflow.star` |
| `send` | `value` | #588: new, a value that encodes as JSON | 2: `examples/merge-order/dependency.star`, `examples/review-loop/workflow.star` |
| `sleep` | `-` | #590: new, a durable sleep that a recovered run does not start again | 2: `examples/queue/workflow.star`, `examples/remediation/workflow.star` |
| `sleep` | `duration` | #590: new | 2: `examples/queue/workflow.star`, `examples/remediation/workflow.star` |
| `sleep` | `name` | #590: new | 2: `examples/queue/workflow.star`, `examples/remediation/workflow.star` |
| `spawn` | `-` | unchanged | 11: `examples/desk/eval.star`, `examples/desk/workflow.star` and 9 more |
| `spawn` | `again` | #1713: new, `true` starts the next attempt of an item whose last run succeeded, in place of reusing that run | 3: `examples/queue/workflow.star`, `examples/remediation/workflow.star` and 1 more |
| `spawn` | `base` | unchanged | 1: `examples/remediation/workflow.star` |
| `spawn` | `entry` | unchanged | 11: `examples/desk/eval.star`, `examples/desk/workflow.star` and 9 more |
| `spawn` | `items` | unchanged | 11: `examples/desk/eval.star`, `examples/desk/workflow.star` and 9 more |
| `spawn` | `name` | unchanged | 11: `examples/desk/eval.star`, `examples/desk/workflow.star` and 9 more |
| `spawn` | `on_open` | #934: new, `"join"` (the default) refuses an item that has an open run, because a joined run would have no parent row, and `"replace"` cancels the open run with its children and starts the next attempt; `beehest run` with no option joins the open run | 1: `examples/planner/workflow.star` |
| `spawn` | `retries` | #594: new, `gather` starts a child that failed again as its next attempt; the result of `gather` has `attempts` | 1: `examples/desk/eval.star` |
| `stream` | `-` | #853: new, reads the redacted agent stream of a child run after a cursor | 1: `examples/supervisor/workflow.star` |
| `stream` | `after` | #853: new, the `next` of an earlier call, or empty | 1: `examples/supervisor/workflow.star` |
| `stream` | `name` | #853: new | 1: `examples/supervisor/workflow.star` |
| `stream` | `run` | #853: new, a run that `spawn` returned | 1: `examples/supervisor/workflow.star` |
| `stream` | `timeout` | #853: new, required | 1: `examples/supervisor/workflow.star` |
| `struct` | `-` | unchanged | 21: `examples/approvals/workflow.star`, `examples/desk/clerk.star` and 19 more |
| `wait` | `-` | unchanged | 14: `examples/approvals/workflow.star`, `examples/desk/eval.star` and 12 more |
| `wait` | `choices` | unchanged | 5: `examples/approvals/workflow.star`, `examples/maintenance/bump.star` and 3 more |
| `wait` | `holds` | #1369: new | 2: `examples/remediation/workflow.star`, `internal/workflow/lib/hold.star` |
| `wait` | `name` | unchanged | 14: `examples/approvals/workflow.star`, `examples/desk/eval.star` and 12 more |
| `wait` | `question` | unchanged | 10: `examples/approvals/workflow.star`, `examples/desk/eval.star` and 8 more |
| `wait` | `quorum` | unchanged | 1: `examples/approvals/workflow.star` |
| `wait` | `remind` | unchanged | 1: `examples/approvals/workflow.star` |
| `wait` | `schema` | #439: new | 2: `examples/research-desk/workflow.star`, `internal/workflow/lib/hold.star` |
| `wait` | `timeout` | unchanged | 7: `examples/approvals/workflow.star`, `examples/incident/workflow.star` and 5 more |
| `wait` | `to` | #1520: needs `via`, and answers are read from the forge | 3: `examples/approvals/workflow.star`, `examples/remediation/workflow.star` and 1 more |
| `wait` | `via` | #1520: new | 3: `examples/approvals/workflow.star`, `examples/remediation/workflow.star` and 1 more |
| `write` | `-` | unchanged | 2: `examples/desk/workflow.star`, `examples/remediation/workflow.star` |
| `write` | `backoff` | #594: new, as on `command` | 1: `examples/desk/workflow.star` |
| `write` | `env` | unchanged | 1: `examples/remediation/workflow.star` |
| `write` | `name` | unchanged | 2: `examples/desk/workflow.star`, `examples/remediation/workflow.star` |
| `write` | `read_back` | unchanged | 1: `examples/desk/workflow.star` |
| `write` | `retries` | #594: new, as on `command`; each try runs the read-back first | 1: `examples/desk/workflow.star` |
| `write` | `run` | unchanged | 2: `examples/desk/workflow.star`, `examples/remediation/workflow.star` |
| `write` | `stdin` | unchanged | 2: `examples/desk/workflow.star`, `examples/remediation/workflow.star` |
| `write` | `timeout` | unchanged | 1: `examples/remediation/workflow.star` |
| `write` | `undo` | unchanged | 1: `examples/desk/workflow.star` |
<!-- /contract:target -->

## The workflow libraries

The files in `internal/workflow/lib` are part of the workflow API. A workflow file loads a function from a library with `load("@beehest//<file>.star", "<name>")`. The tables below list each library and each public function of it. A name that starts with an underscore is private, and a constant is not listed.

A project overrides a library when it copies the file into its workflow folder and loads the copy with `load("//<file>.star", "<name>")`. The engine treats the copy as a project file, so the tables do not cover it.

The test `TestExamples_EveryPublicLibraryFunctionHasARow` in `internal/flow` keeps the tables equal to the code. It reads each library file from disk and fails for these cases:

- A library file with no row in the first table, or a row that names no file.
- A public function with no row in the second table, or a row that names no function of that library.
- A Parameters cell that differs from the signature of the function, with the name of each parameter that differs.
- A Builtins cell that differs from the builtins that the function calls, directly or through a function of the same file. A function that the file loads from another library is not followed.
- An empty Returns cell. The text of the Returns cell is written by hand, and the test does not check its meaning.
- A link in the Prose column whose text is not a heading of the linked page.

The first table lists the prose of each library. The cell `-` means that the library has no prose.

<!-- contract:libraries -->
| Library | Prose |
|---|---|
| `batch.star` | [The batch library](workflow-files.md#the-batch-library) |
| `claims.star` | [`claim_stop`](workflow-files.md#claim_stop), [`branch_stop`](workflow-files.md#branch_stop) |
| `handoff.star` | [`handoff_agent`](workflow-files.md#handoff_agent) |
| `hold.star` | [`hold_item`](workflow-files.md#hold_item), [`hold_unmoved`](workflow-files.md#hold_unmoved) |
| `pull.star` | [`pr_edit`](workflow-files.md#pr_edit), [`issue_edit`](workflow-files.md#issue_edit) |
| `queue.star` | [The queue library and its reads](workflow-files.md#the-queue-library-and-its-reads) |
| `review_fix.star` | [Loading files and pinning](workflow-files.md#loading-files-and-pinning), [`before_review`](workflow-files.md#before_review) |
| `scope.star` | [The scope library](workflow-files.md#the-scope-library) |
| `survival.star` | [The survival library](workflow-files.md#the-survival-library) |
| `threads.star` | [`pr_thread_resolve`](workflow-files.md#pr_thread_resolve) |
<!-- /contract:libraries -->

The second table lists the public functions. Parameters is the signature as the file writes it. Builtins is the sorted list of the builtins that the function calls.

<!-- contract:library -->
| Library | Function | Parameters | Returns | Builtins |
|---|---|---|---|---|
| `batch.star` | `issue_audit` | `landed, integration = 0, name = "", parts = []` | A struct with `findings`, a list of texts, and `note`, a text. | `facts`, `issue_state`, `pr_closing`, `struct` |
| `batch.star` | `batch_merge` | `name, prs, base, repo, hold = "", own = {}, forbid_text = [], gate_run = [], integration = 0, land = True, parts = []` | A struct with the fields merged, rejected, deferred, tip, tree, gates, findings, flaky, note, unproven, moved, host_loss and host_losses. | `base_tip`, `command`, `facts`, `forbidden_patterns`, `gate`, `issue_state`, `landing_proof`, `merge`, `pr_closing`, `struct` |
| `claims.star` | `branch_stop` | `name, pulls = False` | The result of the checks of `preflight`: ok, stop, code and reason. A clear result has ok true. | `item_stop`, `pr_read`, `remote_branch`, `struct` |
| `claims.star` | `claim_stop` | `name, id = "", hold = "", own = {}, own_draft = 0` | The result of the checks of `preflight`: ok, stop, code and reason. A clear result has ok true. | `issue_assignees`, `item_stop`, `pr_read`, `remote_branch`, `struct` |
| `handoff.star` | `handoff_agent` | `item, left, limit, name, **call` | The step that ended the work: the first run, or the last replacement. When the item is held, the call waits for an answer, and `left["held"]` holds the result of `hold_item`. The key `people` of `left` is optional: it is the `people` of that hold. | `agent`, `json`, `patched` |
| `hold.star` | `asked_people` | `people, id` | A dict with the keywords `to` and `via` of a `wait` that only `people` can answer on the issue `id`. An empty list gives an empty dict. | `-` |
| `hold.star` | `hold_check` | `result` | An empty text for a result with no hold note or with a good one, else the reason why `hold_item` refuses the note. It is the `output_check` of the agent step that writes the note. | `json` |
| `hold.star` | `hold_item` | `name, id, raw, forbid_text = [], shown = "", people = [], key = "hold-note"` | A struct with `note` (the text of the note that the call put on the item), `answer` (the option that a person chose) and `by` (the names that the forge proved, or an empty text). The call waits for the answer. | `item_comment`, `item_status`, `json`, `struct`, `wait` |
| `hold.star` | `hold_unmoved` | `name, id, fix, check, again` | A struct with `stop` (True when a person stopped the run, and the item stays on hold) and `text` (the answer for the fix agent, or an empty text). The call waits for the answer. | `item_comment`, `item_status`, `json`, `struct`, `wait` |
| `pull.star` | `edit_pull` | `name, title = "", body = "", expect_title = "", expect_body = "", forbid_text = []` | The result of `pr_edit`. An edit that a forge refuses is its field `error`. | `pr_edit` |
| `pull.star` | `tag_pull` | `name, number = 0, add = [], remove = [], milestone = "", copy_from = 0, forbid_text = []` | The result of `issue_edit`. A label or a milestone that the repository lacks is its field `error`. | `issue_edit` |
| `pull.star` | `pull_checks` | `name, pr = 0, require = []` | The result of `pr_checks`. | `pr_checks` |
| `queue.star` | `queue` | `name, hold = "", label = "", base = "", own = {}, stream = ""` | A struct with `rows`, `free` and `pulls`. | `item_list`, `pr_list`, `pr_merged`, `pr_state`, `run_read`, `struct` |
| `queue.star` | `rank` | `rows, me` | The ready rows in the order of work, as a list. | `-` |
| `review_fix.star` | `candidates_spent` | `-` | The number of candidates that the other runs of the item started. | `earlier_calls` |
| `review_fix.star` | `restart_steps` | `item` | The sentence that tells how to start the item again. | `-` |
| `review_fix.star` | `capped` | `step, name, item` | Nothing. The call fails the run when a cap ended the step. | `-` |
| `review_fix.star` | `kept_history` | `step, name, item` | Nothing. The call fails the run when the step rewrote history. | `-` |
| `review_fix.star` | `stopped_before` | `item, name, head, guard` | The result of the failed check, or None when no check stops the agent. | `preflight` |
| `review_fix.star` | `is_void` | `check` | True for a gate with no failed step and at least one unknown step. | `-` |
| `review_fix.star` | `void_names` | `check` | The names of the unknown steps, joined with commas, or the text unknown. | `-` |
| `review_fix.star` | `is_host_void` | `check` | True for a void gate that lost a job on the build host. | `-` |
| `review_fix.star` | `before_review` | `check, base, allow = None, name = "before-review"` | A struct with `ok`, `findings` and `unrepairable`. | `closing_references`, `command`, `facts`, `paths_outside`, `struct` |
| `review_fix.star` | `review_fix` | `item, impl, review_prompt, fix_prompt, base, steps, rounds = 6, follow_ups = "allow", design_prompt = "", guard = {}, allow = None, review_outputs = [], fix_outputs = [], lane_check = None, lane_check_first = False, gate_when_ready = False, lane_asks = None, lane_answers = None, fix_agent = None, facts = {}, data = None, review_check = None, checks = [], design_after = DESIGN_AFTER, void_reruns = VOID_RERUNS, void_asks = VOID_ASKS, escalate_after = FIX_ESCALATE_AFTER, push_branch = "", idle_timeout = "", review_problem = None` | A struct with head, stopped, exhausted, rejected, design, held, uncommitted, gate, review, verdict, host_losses, host_lost, lanes and ledger. | `agent`, `closing_references`, `command`, `facts`, `gate`, `item_stop`, `json`, `patched`, `paths_outside`, `preflight`, `push`, `struct`, `wait` |
| `scope.star` | `fix_scope` | `name, item = ""` | A struct with `found`, `issues` and `off`. | `earlier_reads`, `pr_closing`, `struct` |
| `scope.star` | `hold_scope` | `name, prs, run = "", own = None` | A struct with `prs`, the members that may land, and `rejected`. | `earlier_reads`, `keep_issues`, `pr_closing`, `struct`, `wait` |
| `survival.star` | `merge_survival` | `name, base, tip` | A struct with `merges`, a list of entries, and `error`, a text. | `command`, `struct` |
| `threads.star` | `resolve_answered` | `name, answered, authors = [], pr = 0` | The ids of the threads that this call resolved, as a list. A thread that is no unresolved thread of the pull request is skipped. | `pr_feedback`, `pr_thread_resolve` |
<!-- /contract:library -->
