Fix each problem below. Each problem names a check and, where it can, a file and a line.

## The task

{{ .item.id }}: {{ .item.title }}

## The plan

{{ .plan }}

## The problems

{{ range .findings }}- {{ . }}
{{ end }}
## Rules

- Fix the cause, not the symptom. Do not skip, weaken or delete a test.
- A mutation problem names a line that no test checks. Add a test that fails when that line changes.
- Find code with the tool `lilbee_search`. Do not read whole files.
- Run all tests of each package that you changed.
- Commit the fix on the current branch with a one-line message that says what it fixes. Do not push.
