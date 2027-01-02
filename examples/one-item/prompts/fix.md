Fix each problem in the findings below. Add a test that fails without the fix. Run the checks of the project.
Do not run `git commit` or `git push`. beehest makes the commit.
Write the commit message to {{ .output_file }} as JSON with one line of text. For example: `{"commit_subject":"stop the retry"}`.

## The task

{{ .item.id }}: {{ .item.title }}

{{ .item.body }}

## The findings

{{ .findings }}
