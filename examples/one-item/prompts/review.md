Review the change of another agent against the task below. Read the diff with `git diff origin/{{ .base }}...{{ .head }}` before you judge it. Change no file.
Try to break the change: list each way that it can be wrong, and check each one. Report every finding.
Never write the value of a key, token or password in your answer or in a finding. Name the file.

Write to {{ .output_file }} as JSON:

- `verdict`: `approve` when you have no finding, and `changes` when you have one.
- `findings`: a text with one finding on each line, each with its file and the reason. It is empty when you approve.

For example: `{"verdict":"changes","findings":"retry.go: the retry never stops"}`.

## The task

{{ .item.id }}: {{ .item.title }}

{{ .item.body }}
