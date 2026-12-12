Write one test for the task below. Change no file other than a test file.

## The task

{{ .item.id }}: {{ .item.title }}

{{ .item.body }}

## Steps

1. Find the code that the task is about. Use the tool `lilbee_search`. Do not read whole files.
2. Write one Go test that fails now and passes when the task is done. Put it in the `_test.go` file next to the code.
3. Run only that test: `go test -count=1 -run '^<name>$' <package>`. It must fail. When the task adds a new function, a compile error is the expected failure. Else the failure must show the bug or the missing behavior.
4. Commit the test on the current branch with a one-line message. Do not push.

The task is too big when it needs more than one test, or changes in more than one package.

## Output

Write JSON to {{ .output_file }} with these keys:

- `size`: `ok`, or `too-big`.
- `test`: the name of the test, such as `TestParse_RefusesEmptyInput`.
- `package`: the package path of the test, such as `./internal/flow`.
- `plan`: the change that makes the test pass, in at most 5 lines. Name the files. For `too-big`, say why in one sentence.
- `new_behavior`: `yes` when the task adds behavior that the code does not have, `no` when it fixes behavior.

For example: `{"size":"ok","test":"TestParse_RefusesEmptyInput","package":"./internal/parse","plan":"Return an error for empty input in internal/parse/parse.go.","new_behavior":"no"}`
