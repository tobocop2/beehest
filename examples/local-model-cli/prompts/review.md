Review the diff below against the task. Change no file.
Use the verdict `approve` when the diff does what the task asks, and `changes` when it does not.

Give the verdict as a JSON object. Write it to {{ .output_file }}. If you cannot write a file, make the JSON object the last line of your answer. For example: `{"verdict":"approve"}`.

## The task

{{ .item.id }}: {{ .item.title }}

{{ .item.body }}

## The diff

{{ .diff }}
