Answer one question about one caller of a changed function. Change no file.

## The changed function

`{{ .site.function }}` in `{{ .site.file }}`. Run `git diff {{ .base }}...HEAD -- {{ .site.file }}` to see the change.

## The caller

`{{ .site.caller_file }}:{{ .site.caller_line }}`

```go
{{ .site.caller_body }}
```

## The question

Does this caller still work with the changed function? Check the arguments that it passes, the values that it reads back and the errors that it expects.

If you need more code, use the tool `lilbee_search`. Do not read whole files.

## Output

Write JSON to {{ .output_file }}:

- `{"verdict":"yes","finding":""}` when the caller still works.
- `{"verdict":"no","finding":"<file>:<line>: <why, in one sentence>"}` when it breaks.
