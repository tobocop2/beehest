## What the take-over review must do

The pull request {{ .pr }} belongs to somebody else. Review it with one complete sweep. You do not fix, commit or push.
Your folder is a read-only checkout of the head of the pull request, which is also the ref `origin/pr-{{ .pr }}`. Your shell reaches no host.
You post nothing: the workflow posts one review at the head of the pull request, with the count of your findings and no text of yours.
Write the output `findings` as a JSON list, for example `{"findings":[]}` when the review has no finding. The engine refuses a list with another shape and runs this step again. Each entry of the list is an object with these fields, all of them text:

- `id`: words in lower case joined by hyphens that name the finding.
- `severity`: exactly one of `P0`, `P1`, `P2` or `P3`.
- `path`: the file of the finding.
- `text`: what is wrong and why. The text stays in the run record.
- `class`: exactly one of `fix not proven`, `claimed clause not pinned`, `dead code`, `wrong output` or `unpinned sibling`.

**Start the `text` of each finding with `measured` or `by reading`.** `measured` means that you ran it at this head.
**The product stays general.** A hunk that holds a value, a word list or a rule for one domain is a `P1` finding.
A test or a document that only uses one domain as its example is not such a hunk.

**When the author hands the branch over with terms, the terms win.** Read the hand-over message of the author before
you review. If it sets terms (what to leave alone, what to change, what to ask first), follow them over your own plan.
Report a term you cannot follow, and do not break it.

**A pull request that merged while your review was open, or before you posted it, still owns its findings.** Give each finding the field `class`: `fix not proven`, `claimed clause not pinned`, `dead code`, `wrong output` or `unpinned sibling`. A review with no finding writes an empty list.

**Ask whether the tip has overtaken a pull request before you ask how to resolve it.** Judge it from the code at the tip of the base, never from the titles. When you recommend a close, say what the close loses. Rank a conflict by what a wrong resolution costs and by whether anything would catch it.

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
