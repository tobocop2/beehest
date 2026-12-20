Do the task below in this work folder. Add or update tests for it. Commit the change on the current branch. Do not push.

{{ if .handoff }}A stopped agent started this task. Continue from its note. Do not redo what the note says is done.

{{ .handoff }}

{{ end }}## The task

{{ .item.id }}: {{ .item.title }}

{{ .item.body }}
