package workflow

import "strings"

// The text of each keyword of the documented builtins. A line is `keyword: text`, or `keyword = default: text` when a call that leaves the keyword out takes a default.
const (
	agentDocs = `
prompt: the prompt text that the agent gets.
model: the name of the model, such as "sonnet". A call without a model fails.
runner: the name of the runner that runs the agent.
inputs: a dict of values that the prompt template reads.
outputs: the names, or the JSON Schemas, of the fields that the agent writes to its output file.
pin: a commit id. The step starts only when the head of the work tree equals it.
resume: the session of an earlier agent step, such as impl.session.
allow_paths: the globs of the paths that the step may change.
output_tries = 1: the number of tries to get a valid output file. It is 1 or more.
edits = True: true when the step may change files. False makes the step read-only.
label: free text that shows in the status line and the ledger. It never changes what the step does.
timeout: a duration text such as "10m" that limits the whole run. No value sets no limit.
idle_timeout: a duration text that limits the time with no output from the agent.
timeout_as_stop = False: true makes a run that timeout or idle_timeout ended a result with the stop "timeout". False makes it a failed step.
max_budget_usd: the cap of the step in dollars. 0 means no cap.
max_context_percent: the share of the context window from 0 to 100 at which the step stops. 0 means no limit.
sandbox: the sandbox of the step, as sandbox(network = [...]) or None.
name: the suffix of the name of the step in the record.
data: a dict that the engine writes to the data file that the prompt names.
skill: the name of a skill folder that the agent CLI loads before the first turn.
`
	commandDocs = `
run: the program and its arguments, as a list of text.
host: the name of the build host that runs the program.
stdin: the text that the program reads on its standard input.
env: a dict of text that the program gets as environment variables.
timeout: a duration text that limits the program.
stop_on_rc: the list of exit codes, from 1 to 255, that end the item.
max_new_processes: the cap of the tasks that the program starts, from 1 to 100000.
slots: the name of the slot class that limits the host jobs of one kind. It needs host.
sandbox: the sandbox of the program, as sandbox(network = [...]) or None.
name: the suffix of the name of the step in the record.
retries = 0: the number of new tries after a failed try, from 0 to 10.
backoff: the wait before the first retry, as a duration text. It needs retries.
failure = "raise": "raise" ends the run on an error of the step. "return" gives the error in the result.
`
	writeDocs = `
run: the program that changes a system outside the run, as a list of text.
read_back: a program that checks if the write is done. It exits with 0 when it is.
undo: a program that reverts the write if main fails.
stdin: the text that the program reads on its standard input.
env: a dict of text that the program gets as environment variables.
timeout: a duration text that limits the program.
name: the suffix of the name of the step in the record.
retries = 0: the number of new tries after a failed try, from 0 to 10.
backoff: the wait before the first retry, as a duration text. It needs retries.
`
	waitDocs = `
question: the question that the wait shows to the owner.
timeout: a duration text. The wait ends with timed_out true at the deadline. No value waits with no deadline.
to: the names of the people who answer.
quorum = 1: the number of people in to who must answer.
choices: the closed set of texts that an answer may be.
remind: the shares of the timeout, each above 0 and below 1, at which the wait reminds the people.
name: the suffix of the name of the step in the record.
schema: a JSON Schema that each answer must fit.
holds: the id of the item that the wait puts on hold once it is open. It needs to, choices or schema.
via: the number of the pull request or issue whose comments answer the people in to. It needs to, and to needs it.
`
	valueDocs = `
sleep.duration: how long the run sleeps, as a duration text such as "90s". It is above zero.
sleep.name: the suffix of the name of the step in the record.
env.name: the name of the environment variable to read.
env.default: the text to return when the variable is not set.
earlier_calls.call: the name of the call to count.
earlier_calls.name: the suffix of the name of the step in the record.
earlier_reads.kind: the kind of step to read, pr_closing or wait.
earlier_reads.name: the name of the steps to read.
earlier_reads.item: the item whose runs are read. It is the item of the run when left out.
earlier_reads.own_run = False: true when the steps of the calling run come first.
host_up.host: the name of a host that build_host of the project declares. The first one is the default.
host_up.name: the suffix of the name of the step in the record.
host_teardown.host: the name of the host to stop. It is the host that host_up recorded when left out.
host_teardown.name: the suffix of the name of the step in the record.
paths_outside.allow: the list of globs that the paths may match.
paths_outside.paths: the list of paths to compare with allow.
closing_references.text: the text to read for closing keywords.
keep_issues.text: the owner line that keeps issues, as keep #N.
patched.name: the name of the patch, such as "plan-first".
sandbox.network: the list of hosts that the program may reach.
`
)

// KeywordDoc is the text of a keyword and the default that a call takes when it leaves the keyword out. Default is "" when the keyword has none.
type KeywordDoc struct {
	Doc     string
	Default string
}

// keywordDocs returns the docs of the documented builtins by builtin name and keyword.
func keywordDocs() map[string]map[string]KeywordDoc {
	docs := map[string]map[string]KeywordDoc{
		agentName: parseDocs(agentDocs), commandName: parseDocs(commandDocs), writeName: parseDocs(writeDocs), waitName: parseDocs(waitDocs),
	}

	for dotted, entry := range parseDocs(valueDocs) {
		name, keyword, _ := strings.Cut(dotted, ".")
		if docs[name] == nil {
			docs[name] = map[string]KeywordDoc{}
		}

		docs[name][keyword] = entry
	}

	return docs
}

// parseDocs reads the lines of a doc text. A line that holds no ": " reads as no entry.
func parseDocs(text string) map[string]KeywordDoc {
	out := map[string]KeywordDoc{}

	for line := range strings.SplitSeq(text, "\n") {
		head, doc, found := strings.Cut(line, ": ")
		if !found {
			continue
		}

		name, def, _ := strings.Cut(head, " = ")
		out[name] = KeywordDoc{Doc: doc, Default: def}
	}

	return out
}

// Described returns the params with the doc and the default of each keyword that has an entry. The registry calls it once for each builtin.
func Described(builtin string, params []Param) []Param {
	docs := keywordDocs()[builtin]

	for i, p := range params {
		entry := docs[p.Name]
		params[i].Doc, params[i].Default = entry.Doc, entry.Default
	}

	return params
}
