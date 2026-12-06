def agent(prompt: str, model: str, runner: str = None, inputs: dict = None, outputs: list = None, pin: str = None, resume: str = None, allow_paths: list = None, output_tries: int = 1, edits: bool = True, label: str = None, timeout: str = None, idle_timeout: str = None, timeout_as_stop: bool = False, max_budget_usd=None, max_context_percent: int = None, sandbox=None, name: str = None, data: dict = None, skill: str = None) -> dict:
    """Run one agent step and return its result: the outputs that the agent wrote, its session, the skills it called and the cost of the step.

    Args:
        prompt: the prompt text that the agent gets.
        model: the name of the model, such as "sonnet". A call without a model fails.
        runner: the name of the runner that runs the agent.
        inputs: a dict of values that the prompt template reads.
        outputs: the names, or the JSON Schemas, of the fields that the agent writes to its output file.
        pin: a commit id. The step starts only when the head of the work tree equals it.
        resume: the session of an earlier agent step, such as impl.session.
        allow_paths: the globs of the paths that the step may change.
        output_tries: the number of tries to get a valid output file. It is 1 or more.
        edits: true when the step may change files. False makes the step read-only.
        label: free text that shows in the status line and the ledger. It never changes what the step does.
        timeout: a duration text such as "10m" that limits the whole run. No value sets no limit.
        idle_timeout: a duration text that limits the time with no output from the agent.
        timeout_as_stop: true makes a run that timeout or idle_timeout ended a result with the stop "timeout". False makes it a failed step.
        max_budget_usd: the cap of the step in dollars. 0 means no cap.
        max_context_percent: the share of the context window from 0 to 100 at which the step stops. 0 means no limit.
        sandbox: the sandbox of the step, as sandbox(network = [...]) or None.
        name: the suffix of the name of the step in the record.
        data: a dict that the engine writes to the data file that the prompt names.
        skill: the name of a skill folder that the agent CLI loads before the first turn.
    """
    pass


def base_tip(base: str, name: str = None) -> dict:
    pass


def cancel(run, name: str = None) -> dict:
    pass


def closing_references(text: str) -> dict:
    """Return the issues that the text closes with a closing keyword, each as #N or owner/repo#N.

    Args:
        text: the text to read for closing keywords.
    """
    pass


def command(run: list, host: str = None, stdin: str = None, env: dict = None, timeout: str = None, stop_on_rc: list = None, max_new_processes: int = None, slots: str = None, sandbox=None, name: str = None, retries: int = 0, backoff: str = None, failure: str = "raise") -> dict:
    """Run a program as a recorded step and return its stdout, stderr and rc.

    Args:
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
        retries: the number of new tries after a failed try, from 0 to 10.
        backoff: the wait before the first retry, as a duration text. It needs retries.
        failure: "raise" ends the run on an error of the step. "return" gives the error in the result.
    """
    pass


def earlier_calls(call: str, name: str = None) -> dict:
    """Return the number of calls of the named step that the earlier runs of the item made.

    Args:
        call: the name of the call to count.
        name: the suffix of the name of the step in the record.
    """
    pass


def earlier_reads(kind: str, name: str, item: str = None, own_run: bool = False) -> dict:
    """Return the recorded results of the earlier steps of one kind and name, newest first.

    Args:
        kind: the kind of step to read, pr_closing or wait.
        name: the name of the steps to read.
        item: the item whose runs are read. It is the item of the run when left out.
        own_run: true when the steps of the calling run come first.
    """
    pass


def env(name: str, default: str = None) -> dict:
    """Read a variable of the engine environment. The value is recorded, so a replay sees the first value.

    Args:
        name: the name of the environment variable to read.
        default: the text to return when the variable is not set.
    """
    pass


def facts() -> dict:
    """Return the facts of the project of the run as a struct."""
    pass


def first_of(runs=None, topics: list = None, timeout: str = None, name: str = None) -> dict:
    pass


def gate(run: list = None, host: str = None, timeout: str = None, head: str = None, base: str = None, pin_base: str = None, name: str = None) -> dict:
    pass


def gather(runs, fail: str = None, timeout: str = None, on_timeout: str = None, name: str = None) -> dict:
    pass


def hand_off(prs: list, base: str, repo: str, name: str) -> dict:
    pass


def host_teardown(host: str = None, name: str = None) -> dict:
    """Stop the build host that this chain launched and return down and reason.

    Args:
        host: the name of the host to stop. It is the host that host_up recorded when left out.
        name: the suffix of the name of the step in the record.
    """
    pass


def host_up(host: str = None, name: str = None) -> dict:
    """Launch the build host of the project when it is absent and return started and host.

    Args:
        host: the name of a host that build_host of the project declares. The first one is the default.
        name: the suffix of the name of the step in the record.
    """
    pass


def integration_pull(base: str, into: str, pr: int = None, title: str = None, name: str = None) -> dict:
    pass


def issue_assignees(repo: str = None, *, number: int, name: str = None) -> dict:
    pass


def issue_state(number: int, name: str = None) -> dict:
    pass


def item_comment(id: str, text: str, key: str, forbid_text: list = None, name: str = None) -> dict:
    pass


def item_create(title: str, key: str, body: str = None, parent: str = None, assignee: str = None, severity: str = None, operator: bool = None, forbid_text: list = None, shared: bool = None, name: str = None) -> dict:
    pass


def item_list(label: str = None, name: str = None) -> dict:
    pass


def item_read(of: str = None, name: str = None) -> dict:
    pass


def item_status(id: str, status: str, name: str = None) -> dict:
    pass


def item_stop(step: str, code: int, reason: str, id: str = None, name: str = None) -> dict:
    pass


def keep_issues(text: str) -> dict:
    """Return the issues of an owner line in the form keep #N, each as #N or owner/repo#N.

    Args:
        text: the owner line that keeps issues, as keep #N.
    """
    pass


def landing_proof(base: str, start, end, landed: list, name: str = None) -> dict:
    pass


def merge(members: list = None, *, base: str, repo: str, gate=None, hold: str = None, own: dict = None, forbid_text: list = None, name: str) -> dict:
    pass


def next_pass(held: str = None, seen: int = None, acked: int = None, posted: list = None, name: str = None) -> dict:
    pass


def now() -> dict:
    """Return the wall clock as RFC 3339 text in UTC, with whole seconds."""
    pass


def patched(name: str) -> dict:
    """Mark the first step of a changed workflow file, so an open run keeps its old path.

    Args:
        name: the name of the patch, such as "plan-first".
    """
    pass


def paths_outside(allow: list, paths: list) -> dict:
    """Return the sorted paths that no glob of allow matches.

    Args:
        allow: the list of globs that the paths may match.
        paths: the list of paths to compare with allow.
    """
    pass


def pr_closing(item: str = None, pr: int = None, name: str = None) -> dict:
    pass


def pr_comment(text: str, key: str, pr: int = None, failure: str = None, forbid_text: list = None, name: str = None) -> dict:
    pass


def pr_feedback(pr: int = None, authors: list = None, bots: bool = None, state: str = None, name: str = None) -> dict:
    pass


def pr_history(item: str = None, name: str = None) -> dict:
    pass


def pr_list(base: str = None, name: str = None) -> dict:
    pass


def pr_merged(base: str, name: str = None) -> dict:
    pass


def pr_open(title: str, base: str, body: str = None, parent: str = None, forbid_text: list = None, name: str = None) -> dict:
    pass


def pr_read(id: str = None, name: str = None) -> dict:
    pass


def pr_review(head: str, event: str, text: str, key: str, pr: int = None, failure: str = None, forbid_text: list = None, name: str = None) -> dict:
    pass


def pr_state(pr: int, name: str = None) -> dict:
    pass


def pr_take(pr: int, me: str, idle: str, grace: str, step: str, name: str = None) -> dict:
    pass


def pr_thread_resolve(thread: str, pr: int = None, failure: str = None, name: str = None) -> dict:
    pass


def preflight(head: str = None, base: str = None, id: str = None, name: str = None) -> dict:
    pass


def progress(runs, key: str, name: str = None) -> dict:
    pass


def publish(key: str, value, name: str = None) -> dict:
    pass


def push(branch: str, head: str, expect: str = None, name: str = None) -> dict:
    pass


def recv(topic: str, timeout: str, name: str = None) -> dict:
    pass


def round_cut(old: str, new: str, pr: int, trunk: str, name: str = None) -> dict:
    pass


def round_land(pr: int, head: str, base_tip: str, gate=None, approved: bool = None, name: str = None) -> dict:
    pass


def round_pass(name: str = None) -> dict:
    pass


def round_sync(base: str, trunk: str, name: str = None) -> dict:
    pass


def run_read(items: list, name: str = None) -> dict:
    pass


def sandbox(network: list = None) -> dict:
    """Make the sandbox value for the sandbox keyword of a command step.

    Args:
        network: the list of hosts that the program may reach.
    """
    pass


def send(to, topic: str, value, name: str = None) -> dict:
    pass


def sleep(duration: str, name: str = None) -> dict:
    """Pause the run for the duration and return a struct with slept, the seconds that this run slept.

    Args:
        duration: how long the run sleeps, as a duration text such as "90s". It is above zero.
        name: the suffix of the name of the step in the record.
    """
    pass


def spawn(items: list, entry: str = None, base: str = None, name: str = None, retries: int = None, on_open: str = None) -> dict:
    pass


def stream(run, after: str = None, *, timeout: str, name: str = None) -> dict:
    pass


def struct(**kwargs) -> dict:
    """Make a struct from any keywords."""
    pass


def wait(question: str = None, timeout: str = None, to: list = None, quorum: int = 1, choices: list = None, remind: list = None, name: str = None, schema=None, holds: str = None, via: int = None) -> dict:
    """Ask the owner a question and return the answer, or timed_out true at the deadline.

    Args:
        question: the question that the wait shows to the owner.
        timeout: a duration text. The wait ends with timed_out true at the deadline. No value waits with no deadline.
        to: the names of the people who answer.
        quorum: the number of people in to who must answer.
        choices: the closed set of texts that an answer may be.
        remind: the shares of the timeout, each above 0 and below 1, at which the wait reminds the people.
        name: the suffix of the name of the step in the record.
        schema: a JSON Schema that each answer must fit.
        holds: the id of the item that the wait puts on hold once it is open. It needs to, choices or schema.
        via: the number of the pull request or issue whose comments answer the people in to. It needs to, and to needs it.
    """
    pass


def write(run: list, read_back: list = None, undo: list = None, stdin: str = None, env: dict = None, timeout: str = None, name: str = None, retries: int = 0, backoff: str = None) -> dict:
    """Run a program that changes a system outside the run, with a read-back and an undo, and return its result.

    Args:
        run: the program that changes a system outside the run, as a list of text.
        read_back: a program that checks if the write is done. It exits with 0 when it is.
        undo: a program that reverts the write if main fails.
        stdin: the text that the program reads on its standard input.
        env: a dict of text that the program gets as environment variables.
        timeout: a duration text that limits the program.
        name: the suffix of the name of the step in the record.
        retries: the number of new tries after a failed try, from 0 to 10.
        backoff: the wait before the first retry, as a duration text. It needs retries.
    """
    pass
