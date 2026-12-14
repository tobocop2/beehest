Make the test `{{ .test }}` in `{{ .package }}` pass. Change only what the plan names.

## The task

{{ .item.id }}: {{ .item.title }}

{{ .item.body }}

## The plan

{{ .plan }}

## Rules

- Find code with the tool `lilbee_search`. Do not read whole files.
- Do not change the test `{{ .test }}`.
- Do not add a setting, a flag or a fallback that the plan does not name.
- Run the test first: `go test -count=1 -run '^{{ .test }}$' {{ .package }}`. Then run all tests of each package that you changed.
- Commit the change on the current branch with a one-line message that says what it fixes. Do not push.

When the tests pass, stop.
