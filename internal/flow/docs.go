package flow

import "strings"

// coreDocs is the text of each builtin that needs no repository and no tracker. A line is `name: text`.
const coreDocs = `
agent: Run one agent step and return its result: the outputs that the agent wrote, its session, the skills it called and the cost of the step.
closing_references: Return the issues that the text closes with a closing keyword, each as #N or owner/repo#N.
keep_issues: Return the issues of an owner line in the form keep #N, each as #N or owner/repo#N.
command: Run a program as a recorded step and return its stdout, stderr and rc.
earlier_calls: Return the number of calls of the named step that the earlier runs of the item made.
earlier_reads: Return the recorded results of the earlier steps of one kind and name, newest first.
env: Read a variable of the engine environment. The value is recorded, so a replay sees the first value.
facts: Return the facts of the project of the run as a struct.
host_teardown: Stop the build host that this chain launched and return down and reason.
host_up: Launch the build host of the project when it is absent and return started and host.
now: Return the wall clock as RFC 3339 text in UTC, with whole seconds.
paths_outside: Return the sorted paths that no glob of allow matches.
patched: Mark the first step of a changed workflow file, so an open run keeps its old path.
sandbox: Make the sandbox value for the sandbox keyword of a command step.
sleep: Pause the run for the duration and return a struct with slept, the seconds that this run slept.
struct: Make a struct from any keywords.
wait: Ask the owner a question and return the answer, or timed_out true at the deadline.
write: Run a program that changes a system outside the run, with a read-back and an undo, and return its result.
`

// builtinDocs reads the docs of coreDocs by builtin name.
func builtinDocs() map[string]string {
	docs := map[string]string{}

	for line := range strings.SplitSeq(coreDocs, "\n") {
		if name, doc, found := strings.Cut(line, ": "); found {
			docs[name] = doc
		}
	}

	return docs
}
