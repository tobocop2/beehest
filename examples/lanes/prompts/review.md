Review the commit that is checked out in this work folder against the item. Change no file.

Write the verdict to {{ .output_file }} as JSON. Use `approve` when the commit does what the item asks and its tests prove it, and `changes` when it does not. For example: `{"verdict":"changes"}`.

## The item

{{ .item.id }}: {{ .item.title }}
