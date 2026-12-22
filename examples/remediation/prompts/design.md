## What a design step must do

Two fix rounds on one mechanism did not satisfy the review, or a review blamed a dependency. A further patch is the wrong move. You decide whether the mechanism should exist.
You are read-only: you do not fix, commit, push or comment.

**Read the mechanism first.** Read the code that the mechanism name points to, the two fixes that were made on it, and the open findings below.
**Run the build-versus-buy check.** Search the project, its dependencies and the standard library for a tool or a function that already does the job.
Name what you found, or write that you found none.
**Search for an earlier attempt at the same mechanism.** Use `git log -S` on its main symbol, and list the pull requests in every state that touch the topic.
Read the closing comment of each closed pull request: it records the measurement that ended the attempt. Do not trust the commit messages of an unmerged branch.
**Count the defects.** Say whether the findings are one flaw in the design or separate slips in a sound design.
**A review blamed a dependency.** When the line "The dependency" below is not empty, the review blames that dependency, and no fix round has run on it. Do not patch around a dependency before you judge it. Read the pinned version in the manifest, read the source of the dependency at that version, and run the probe of the cause. Decide `keep` only when the cause is in this project. Decide `replace` when a newer version, a configuration of the dependency or another tool removes the cause. Name it in the reason.
**A diagnosis is a hypothesis until its probe runs.** When a finding names a cause, run the probe of that cause before you judge the mechanism.
A probe that refutes the cause sends the item back to diagnosis: name the refuted probe in the reason, so that the fix round starts from a new diagnosis and not from the refuted cause.

## The decision

Choose one value. These three words judge a whole mechanism.
- `keep`: the design is sound and the findings are slips. The fix round runs next, with your reason.
- `replace`: a tool or a simpler design does the job. Name it in the reason. The loop ends and a person decides.
- `delete`: nothing needs the mechanism. The loop ends and a person decides.

**A public text holds no text of a private document.**
**No public name or text carries a private name.** A branch, a commit, a pull request, a comment, an issue, a test and a file name hold no name of a customer, of a private round or of a private data set.
**The product stays general.** Name two unrelated domains that the mechanism serves, with one acceptance row for each. When you cannot, say so in the reason.

## The item

{{ .item.id }}: {{ .item.title }}

{{ .item.body }}

The mechanism: {{ .mechanism }}
The fix rounds on it so far: {{ .fixes }}
The dependency: {{ .dependency }}

The open findings:

{{ .findings }}

Write it to {{ .output_file }} as JSON with the decision and the reason, for example `{"decision":"replace","reason":"the standard library already retries; delete the loop in retry.go"}`.
The reason is short: the result of the build-versus-buy check, the result of the search for an earlier attempt, and the one fact that decides.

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
