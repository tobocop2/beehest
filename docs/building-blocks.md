# Building blocks

A workflow file is made of the calls on this page. beehest writes the list from its code, so it shows each call that your binary has.

Each block takes its arguments by name, and some take the first ones by position. The [workflow API](design/workflow-api.md) gives the rules of the language, and [workflow files](design/workflow-files.md) says which steps are not safe to repeat after a crash.

<!-- blocks:begin, written by make docs-blocks -->
<!-- blocks:end -->

## How blocks combine

A workflow is ordinary Starlark. A `for` loop repeats blocks, such as three rounds of test and review. A function gives a set of blocks one name. A `load` statement shares that function between workflow files.

The files under `@beehest//` hold ready-made functions that you can load. See [workflow files](design/workflow-files.md).
