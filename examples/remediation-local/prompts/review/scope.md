Answer one question about the change. Change no file.

## The task

{{ .item.id }}: {{ .item.title }}

## The plan

{{ .plan }}

## The question

Run `git diff --stat {{ .base }}...HEAD`, then `git diff {{ .base }}...HEAD`.

Does the change do only what the plan names? The answer is no for a new setting, flag or fallback that the plan does not name, for a cleanup of other code, and for a change to another feature.

Find code with the tool `lilbee_search`. Do not read whole files.

## Output

Write JSON to {{ .output_file }}:

- `{"verdict":"yes","finding":""}` when the answer is yes.
- `{"verdict":"no","finding":"<file>:<line>: <why, in one sentence>"}` when the answer is no.
