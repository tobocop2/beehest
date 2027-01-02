Make the change that the task asks for, and follow the design. Add or update tests for it. Run the checks of the project.
Do not run `git commit` or `git push`. beehest makes the commit.
Write the commit message to {{ .output_file }} as JSON with one line of text. For example: `{"commit_subject":"count every item"}`.

## The task

{{ .item.id }}: {{ .item.title }}

{{ .item.body }}

## The design

{{ .design }}
