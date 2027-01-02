Sweep your own change before anybody else reads it. Read `git diff origin/{{ .base }}` from the first line to the last.
Repair each fault that you find: a wrong result, an input that the change does not handle, a test that cannot fail, text that the change made wrong. Run the checks of the project.
Do not run `git commit` or `git push`. beehest makes the commit.
If you changed a file, write the commit message to {{ .output_file }} as JSON with one line of text. For example: `{"commit_subject":"count every item"}`.

## The task

{{ .item.id }}: {{ .item.title }}

{{ .item.body }}
