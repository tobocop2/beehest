{{ if .by }}{{ .by }} answered your question.{{ else }}A person answered your question. The record names nobody, so do not write who decided.{{ end }} You stopped with a `hold` note, and this session goes on from there.

## Your note

{{ .note }}

## The answer

{{ .answer }}

The answer is one of the options of your note. Do what it says, and go on from the point where you stopped. Keep your earlier work: add commits, and never amend, squash or reset. beehest writes each commit again and keeps its first line only; do not quote the id of a commit you made.
If the answer says to accept the head as it is, make no change and write the report again.

## Report

Write the report again as the output `report`, with the same four tables. Each row of `## Claims` names the head that you end at, and a line says "no background commands left".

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

Write the output `uncaused` as before. Write the outputs `resolved` and `wontfix` as before if your task has them.
Write the output `hold` as an empty text. Write a new note in the same form only when the answer leaves a question that you cannot decide: the run asks again, at most three times. The output file needs only `hold` when you write a new note.
{{ if .draft_text }}Write the outputs `pr_title` and `pr_text` again: the title and the text of the pull request at your new head. If the answer took a part out of the work, say in the text what the change leaves out. Write no closing keyword such as `Closes #1`: the run adds the closing line.
{{ end }}
Write the outputs to {{ .output_file }} as JSON, as text values, for example `{"report":"# Report\n...","uncaused":"[]","hold":""{{ if .draft_text }},"pr_title":"...","pr_text":"..."{{ end }}}`. Add `resolved` and `wontfix` to it if your task has them.

Send no separate message with the report: the end-of-turn text goes to the orchestrator already.
