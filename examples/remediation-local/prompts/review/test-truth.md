Answer one question about the change. Change no file.

## The task

{{ .item.id }}: {{ .item.title }}

{{ .item.body }}

## The question

Run `git diff {{ .base }}...HEAD -- '*_test.go'`. Read the test `{{ .test }}`.

Does the test check what the task asks for? The answer is no when the test passes with the task undone, checks another behavior, or only checks that no error occurs.

Find code with the tool `lilbee_search`. Do not read whole files.

## Output

Write JSON to {{ .output_file }}:

- `{"verdict":"yes","finding":""}` when the answer is yes.
- `{"verdict":"no","finding":"<file>:<line>: <why, in one sentence>"}` when the answer is no.
