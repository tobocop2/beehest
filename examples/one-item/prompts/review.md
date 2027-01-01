Review {{ .scope }} against the task below. Read the diff with `git diff {{ .since }}...{{ .head }}` before you judge it. Change no file.
Try to break the change: list each way that it can be wrong, and check each one. Report every finding.
The fix agent gets your answer. Write each finding in it, with its file and the reason.
Never write the value of a key, token or password in your answer or in a finding. Name the file.

The rules that the last step broke, one for each line, or nothing. Report each one as a finding:
{{ .violations }}

The file {{ .data_file }} holds the key `ledger`: the findings of the earlier reviews, each with `id`, `path`, `severity`, `text` and `state`.

Write to {{ .output_file }} as JSON:

- `verdict`: `approve` when no finding is open, `changes` when one is, and `reject` when no fix can repair the change.
- `findings`: a text that holds a JSON list of the open findings. Each one has the text keys `id`, `severity`, `path` and `text`. Use the `id` of the ledger for a known finding, and an empty `id` for a new one.
- `mechanism`: the one file that the open findings are about, or an empty text.
- `dependency`: the dependency that the open findings blame, or an empty text.

For example: `{"verdict":"changes","findings":"[{\"id\":\"\",\"severity\":\"blocking\",\"path\":\"retry.go\",\"text\":\"the retry never stops\"}]","mechanism":"retry.go","dependency":""}`.

## The task

{{ .item.id }}: {{ .item.title }}

{{ .item.body }}
