The review loop used all of its rounds, and a person ruled on each open finding.

The ruling:

{{ .ruling }}

For each finding that the ruling says to fix, fix it in the item worktree and commit. beehest writes each commit again and keeps its first line only; do not quote the id of a commit you made. For each finding that the ruling says to park, write down the cost and do not change the code. Do not start a new review.

{{ if .draft }}## The text of the pull request

The last title of the lanes is: {{ .draft.title }}

The last text of the lanes is:

{{ .draft.text }}

Write the outputs `pr_title` and `pr_text`. If your commits make a sentence of these words false, write the whole new title and the whole new text. If they still hold, write both outputs as empty texts. Write no closing keyword such as `Closes #1`: the run adds the closing line. Both texts are public.

{{ end }}## Filing the parked findings

**A reproducer goes into a public text only after it ran at the commit that the text names.** Quote its output, and show a control row that changes.
**A public text holds no text of a private document.**
**No public name or text carries a private name.** A branch, a commit, a pull request, a comment, an issue, a test and a file name hold no name of a customer, of a private round or of a private data set.

Each finding that stays open after your work is filed as its own issue by the workflow. You write the issue text; you do not file it. A finding that you fixed is not filed.

Write the output `parked` as a text that holds a JSON list, for example `{"parked":"[]"}` when no finding stays open. Each entry of the list is an object with these fields:

- `id`: words in lower case joined by hyphens that name the finding. The same finding always gets the same id. The workflow files one issue for each id and never two.
- `title`: a short title that names the problem.
- `body`: the issue text in the issue template of the repository. Read the template among the convention files of the facts below. Write the problem, the fix you would make, and the result you expect. Write no ID of a tracker item, no lane name, no round path and no attribution.
- `found`: how the finding was found. Name the commit and the exact command or input, and the output verbatim. A stranger must repeat it from the issue alone.
- `severity`: exactly one of `P0`, `P1`, `P2` or `P3`. Severity is operator-first: an issue that an operator hits in normal use is never below `P2`, and any other issue is never above `P2`.
- `operator`: `true` when an operator hits the finding in normal use, otherwise `false`.

Do not assign the issue to anyone. An issue with no assignee stays in the queue.
{{ with index .facts.vars "round" }}{{ with index . "issue_headings" }}The round sets `issue_headings`: write each of these headings as a whole line of the `body`, spelled as listed:{{ range . }} `{{ . }}`{{ end }}. An entry whose `body` lacks one is a bad entry.
{{ end }}{{ end }}

Write it to {{ .output_file }} as JSON.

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
