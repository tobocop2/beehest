Answer one question about the change. Change no file.

## The rules

{{ range .conventions }}- {{ . }}
{{ end }}
## The question

Run `git diff {{ .base }}...HEAD`.

Does the change keep every rule in the list? Check each rule against the added lines only.

Find code with the tool `lilbee_search`. Do not read whole files.

## Output

Write JSON to {{ .output_file }}:

- `{"verdict":"yes","finding":""}` when the change keeps every rule.
- `{"verdict":"no","finding":"<file>:<line>: <the rule>: <why, in one sentence>"}` for the first rule that it breaks.
