Answer one question about the change. Change no file.

## The question

Run `git diff {{ .base }}...HEAD`.

Does the product code stay general? The answer is no when a file that is not a test builds in one data set, one customer, one test corpus or one question. Examples: a list of words from one domain, a pattern for the ids of one customer, a special case for one test file. Test files may hold such data.

Find code with the tool `lilbee_search`. Do not read whole files.

## Output

Write JSON to {{ .output_file }}:

- `{"verdict":"yes","finding":""}` when the answer is yes.
- `{"verdict":"no","finding":"<file>:<line>: <why, in one sentence>"}` when the answer is no.
