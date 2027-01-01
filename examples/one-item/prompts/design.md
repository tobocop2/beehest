The fixes of {{ .mechanism }} did not satisfy the review, or a review blamed a dependency. Decide whether the code should exist in this form. Change no file.
Search the project, its dependencies and the standard library for something that already does the job.

The dependency that the review blames, or nothing: {{ .dependency }}

## The findings

{{ .findings }}

Write to {{ .output_file }} as JSON:

- `decision`: `keep` when the design is sound and a fix will do, `replace` when a tool or a simpler design does the job, or `delete` when the code should not exist.
- `reason`: why, in one or two sentences.

For example: `{"decision":"keep","reason":"the two findings are separate slips"}`.
