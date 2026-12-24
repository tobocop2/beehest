{{ if .handoff }}## Hand-off from the agent before you

The agent before you reached its context cap and stopped. Start from its note below. Do not redo the work that the note names as done.

{{ .handoff }}

{{ end }}The review skill is loaded. Run it on the change that you made in this session.

Iterate until a pass finds no defect. Commit each fix as its own commit. Never amend, squash or reset: the history stays. beehest writes each commit again and keeps its first line only; do not quote the id of a commit you made.

Run only the tests that you change, by name, in the work folder. The engine runs the gate.
**Read a log only by its summary lines** (rc, test results, `uniq -c` error sites, arm verdicts); never a whole log or its `tail`.

## Report

Write the report again as the output `report`, with the same four tables. The run checks it: each row of `## Claims` names the head that you end at, and a line says "no background commands left".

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

Add the number of passes that the sweep made. Write it to {{ .output_file }} as JSON, as a text, for example `{"report":"# Report\n..."}`.

Send no separate message with the report: the end-of-turn text goes to the orchestrator already.
