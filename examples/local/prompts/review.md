Review the whole change of this item against the task below: every commit from `{{ .since }}` to `{{ .head }}`, not only the last one. Change no file.
Read the diff with `git diff {{ .since }}...{{ .head }}` before you judge it.
List each problem you find. Name the file and the line.

Write the verdict to {{ .output_file }} as JSON. Use `approve` when no problem blocks the change, and `changes` when one does. For example: `{"verdict":"approve"}`.

## The task

{{ .item.id }}: {{ .item.title }}

{{ .item.body }}
