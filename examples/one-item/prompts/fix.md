Fix each problem in the findings below. Add a test that fails without the fix. Run the checks of the project.
Do not run `git commit` or `git push`. beehest makes the commit.

The file {{ .data_file }} holds the key `ledger`: the open findings, each with its `id`.

Write to {{ .output_file }} as JSON:

- `commit_subject`: one line of text.
- `resolved`: a text that holds a JSON list of the ids that you fixed.
- `wontfix`: a text that holds a JSON list of the findings that stay, each with the keys `id` and `reason`.

For example: `{"commit_subject":"stop the retry","resolved":"[\"f-1\"]","wontfix":"[]"}`.

## The task

{{ .item.id }}: {{ .item.title }}

{{ .item.body }}

## The findings

{{ .findings }}
