Make the change that the task asks for. Change nothing else. Do not run `git commit` or `git push`. beehest makes the commit.
Write the commit message to {{ .output_file }} as JSON with one line of text. For example: `{"commit_subject":"add the greeting file"}`.

## The task

{{ .item.id }}: {{ .item.title }}

{{ .item.body }}
