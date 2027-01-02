class AgentResult:
    """The fields of the result of agent."""

    text = None
    session = None
    transcript = None
    head_sha = None
    violations = None
    stop = None
    cost_usd = None
    cost_estimated = None
    cost_unknown = None
    input_tokens = None
    cached_input_tokens = None
    output_tokens = None
    reasoning_tokens = None
    rewrote = None
    committed = None
    skills = None
    commit_subject = None
    commit_body = None
    uncommitted = None


def agent(prompt: str, model: str, runner: str = None, inputs: dict = None, outputs: list = None, pin: str = None, resume: str = None, allow_paths: list = None, output_tries: int = 1, edits: bool = True, label: str = None, timeout: str = None, idle_timeout: str = None, timeout_as_stop: bool = False, max_budget_usd=None, max_context_percent: int = None, sandbox=None, name: str = None, data: dict = None, skill: str = None, fallback: dict = None, subagents: bool = False, at: str = None, sole_output: str = None, output_check=None) -> AgentResult:
    """Run one agent step and return its result: the outputs that the agent wrote, its session, the skills it called and the cost of the step.

    Args:
        prompt: the path of the prompt file that the agent gets. A relative path starts at the folder of the workflow file.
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
        fallback: a dict {"model": text, "runner": text, "free": True}. The step runs on that free model and runner while the usage window of its own runner is spent.
        subagents: true when the agent may start subagents. False takes the subagent tools of the agent CLI away.
        at: the head that a pr_fetch of this run returned. The step runs in a read-only checkout of the pull request at that commit. Any other commit is refused, and so is a step that may edit. After a pr_fetch, a call with edits = False needs at. An empty text reads the item folder.
        sole_output: the name in outputs that may stand alone. When the agent writes a text in it that is not blank, it may leave out the other outputs, and each one it left out is an empty text.
        output_check: a function of one argument, the result of the step. It returns an empty text for good outputs, else what is wrong with them. A reason refuses the output file, so the next try corrects it. It calls no builtin but struct.
    """
    pass


class BaseFetchResult:
    """The fields of the result of base_fetch."""

    fetched = None


def base_fetch(base: str, name: str = None) -> BaseFetchResult:
    """Fetch a base branch into the worktree of the item, so that the next steps read it as the remote holds it, and return fetched. fetched is false for the base of the item, which the run fetched before this call.

    Args:
        base: the name of the branch on the remote, such as main. The next steps read it as origin/<base>.
        name: the suffix of the name of the step in the record.
    """
    pass


class BaseTipResult:
    """The fields of the result of base_tip."""

    commit = None
    refused = None
    tree = None


def base_tip(base: str, members: list, name: str = None) -> BaseTipResult:
    """Fetch the base branch and return commit, tree and refused: the tip commit of the base on the forge, its tree, and the members that a run of an own item may not build, each with item and reason. A tip with no commit ends the step.

    Args:
        base: the name of the base branch to read.
        members: the item ids of the pull requests that the run folds onto the tip, or an empty list when it folds none. A call with no members is refused. A member whose pull request another account wrote, that has no pull request, or whose author cannot be read is refused. A run pinned to a build host with credentials = "none" refuses none.
        name: the suffix of the name of the step in the record.
    """
    pass


class CancelResult:
    """The fields of the result of cancel."""

    cancelled = None


def cancel(run, name: str = None) -> CancelResult:
    """End one run that spawn or round_pass returned, with its children, and return a flag that is true when this call ended the run. A run that already ended stays as it is.

    Args:
        run: one run from the result of spawn, or one run that round_pass returned. A run that neither call returned in this run fails the call.
        name: the suffix of the name of the step in the record.
    """
    pass


class CiSweepResult:
    """The fields of the result of ci_sweep."""

    cancelled = None
    rerun = None
    error = None


def ci_sweep(branch: str, kind: str, tip: str = None, gate_green: bool = None, name: str = None) -> CiSweepResult:
    """Cancel or rerun the Actions runs of a branch for a project that sets vars.ci_once, and return two lists, the ids of the runs that it canceled and the ids of the runs that it reran, and error, the failed read or write of the forge that ended the call early or the empty text. A lane branch has each run that is queued or in progress canceled. An integration branch has the runs of other commits canceled, and the runs of the tip canceled until gate_green is true. When gate_green is true, the newest canceled run of each workflow at the tip is rerun once. Only a run that a push or a pull request of this repository started is touched. A run of the commit that the branch is at now is not canceled because tip is old. The trunk is refused for every kind. A repository with no active workflow is left as it is. A forge that has no runs ability gives an error of the step.

    Args:
        branch: the name of the branch whose Actions runs the call reads. It is not empty.
        kind: the kind of the branch: "lane", "integration" or "trunk".
        tip: the full 40-character commit id at the tip of the branch. An integration branch needs it.
        gate_green: true when the host gate at the tip is green. It is false when left out.
        name: the suffix of the name of the step in the record.
    """
    pass


def closing_references(text: str) -> dict:
    """Return the issues that the text closes with a closing keyword, each as #N or owner/repo#N.

    Args:
        text: the text to read for closing keywords.
    """
    pass


class CommandResult:
    """The fields of the result of command."""

    stdout = None
    stderr = None
    rc = None
    attempts = None
    error = None


def command(run: list, host: str = None, stdin: str = None, env: dict = None, timeout: str = None, stop_on_rc: list = None, max_new_processes: int = None, slots: str = None, sandbox=None, at: str = None, name: str = None, retries: int = 0, backoff: str = None, failure: str = "raise") -> CommandResult:
    """Run a program as a recorded step and return its stdout, stderr and rc. With host, the program gets files of the repository only with at.

    Args:
        run: the program and its arguments, as a list of text.
        host: the build host that runs the program. Any text that is not empty selects it: the host that host_up chose, or the default host of the project. No value runs the program on this machine.
        stdin: the text that the program reads on its standard input.
        env: a dict of text that the program gets as environment variables.
        timeout: a duration text that limits the program.
        stop_on_rc: the list of exit codes, from 1 to 255, that end the item.
        max_new_processes: the cap of the tasks that the program starts, from 1 to 100000.
        slots: the name of the slot class that limits the host jobs of one kind. It needs host.
        sandbox: the sandbox of the program, as sandbox(network = [...]) or None.
        at: the head that a gate or a pr_fetch of this run returned. The program runs in a checkout at that commit, and with host in a clone on the build host. Any other commit is refused. After a pr_fetch, a call needs at. An empty text runs the program in the item folder.
        name: the suffix of the name of the step in the record.
        retries: the number of new tries after a failed try, from 0 to 10.
        backoff: the wait before the first retry, as a duration text. It needs retries.
        failure: "raise" ends the run on an error of the step. "return" gives the error in the result.
    """
    pass


class EarlierCallsResult:
    """The fields of the result of earlier_calls."""

    count = None


def earlier_calls(call: str, name: str = None) -> EarlierCallsResult:
    """Return the number of calls of the named step that the earlier runs of the item made.

    Args:
        call: the name of the call to count.
        name: the suffix of the name of the step in the record.
    """
    pass


class EarlierReadsResult:
    """The fields of the result of earlier_reads."""

    reads = None


def earlier_reads(kind: str, name: str, item: str = None, own_run: bool = False) -> EarlierReadsResult:
    """Return the recorded results of the earlier steps of one kind and name, newest first.

    Args:
        kind: the kind of step to read, pr_closing or wait. A read of wait also has the title and the body of the item that its run read.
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


class FactsResult:
    """The fields of the result of facts."""

    repo = None
    source = None
    forge = None
    tracker = None
    base_branch = None
    gate = None
    gate_steps = None
    build_host = None
    vars = None
    runners = None


def facts() -> FactsResult:
    """Return the facts of the project of the run as a struct."""
    pass


class FirstOfResult:
    """The fields of the result of first_of."""

    kind = None
    run = None
    outcome = None
    runs = None
    message = None


def first_of(runs=None, topics: list = None, timeout: str = None, name: str = None) -> FirstOfResult:
    """Wait for the first of an ended run, a message on a listed topic, or the timeout. Return kind, run, outcome, runs and message.

    Args:
        runs: the result of spawn or round_pass, or a list of its runs. A run that neither call returned in this run fails the call. A run that an earlier first_of call returned does not win again.
        topics: the topics of the messages to wait for. A message on one of them ends the call with kind "message".
        timeout: a duration text above zero. The call returns kind "timer" at this time. No value waits with no deadline.
        name: the suffix of the name of the step in the record.
    """
    pass


def forbidden_patterns(text: str, forbid_text: list) -> dict:
    """Return the positions of the forbid_text patterns that a line of the text matches, counted from 1.

    Args:
        text: the text to test, line by line.
        forbid_text: the list of RE2 patterns to test the text with.
    """
    pass


class GateResult:
    """The fields of the result of gate."""

    passed = None
    head = None
    tree = None
    report = None
    steps = None
    required = None
    host_loss = None
    host_losses = None
    step = None
    failure = None


def gate(run: list = None, host: str = None, timeout: str = None, head: str = None, base: str = None, pin_base: str = None, at: str = None, name: str = None) -> GateResult:
    """Run the gate of the project on the pull request of the item, or the program that run names, and return passed, head, tree, report, steps, required, host_loss, host_losses, step and failure. The gate passes when every step passes, or when the program exits with 0.

    Args:
        run: the program to run as the gate, as a list of text. The gate passes when the program exits with 0. No value runs the gate of the project.
        host: used with run only. Any text that is not empty runs the program on the build host: the host that host_up chose, or the default host of the project. No value runs the program on this machine. A gate with no run takes its host from the project.
        timeout: a duration text that limits the program that run names. A gate with no run ignores it.
        head: the head of the pull request that the gate runs for. It is the head on the forge when left out. A gate of a newer head stops this gate. It does not choose the commit that the gate tests: that is the head of the item folder, or the commit in at.
        base: the base branch of a candidate head. Each step gets the variables BEEHEST_BASE and BEEHEST_BASE_SHA, and the pin file is read from this branch.
        pin_base: the branch that the pin file is read from. It wins over base for the pin file and turns on no check of a candidate.
        at: the head that a pr_fetch of this run returned. The gate tests that commit and reports it. Any other commit is refused, and so is a call with run and host. After a pr_fetch, a gate needs at. An empty text tests the item folder.
        name: the suffix of the name of the step in the record.
    """
    pass


class GatherResult:
    """The fields of the result of gather."""

    results = None


def gather(runs, fail: str = None, timeout: str = None, on_timeout: str = None, name: str = None) -> GatherResult:
    """Wait for the runs that spawn or round_pass returned and return results, one outcome for each run in call order. With fail "raise", the call fails after the first failed run.

    Args:
        runs: the result of spawn or round_pass, or a list of its runs. A run that neither call returned in this run fails the call.
        fail: "return" gives every outcome to the workflow. "raise" cancels the open runs at the first failed run and then fails the call. The call uses "return" when left out.
        timeout: a duration text above zero that limits the wait of the whole group. No value waits with no deadline.
        on_timeout: "cancel" cancels the runs that are still open at the timeout. "return" leaves them open. It needs timeout, and the call uses "cancel" when left out.
        name: the suffix of the name of the step in the record.
    """
    pass


class HandOffResult:
    """The fields of the result of hand_off."""

    merged = None
    rejected = None
    deferred = None
    tip = None
    tree = None
    gates = None
    findings = None
    note = None
    unproven = None
    moved = None
    host_loss = None
    host_losses = None


def hand_off(prs: list, base: str, repo: str, own: dict, hold: str = None, forbid_text: list = None, *, name: str) -> HandOffResult:
    """Run the guards of merge on each pull request, mark it ready for the owner and watch it until each one is merged, closed, held back or moved. Return merged, rejected, deferred, tip, tree, gates, findings, note, unproven, moved, host_loss and host_losses. Only merged, rejected, deferred, note and moved hold data. It lands nothing itself.

    Args:
        prs: the pull requests to hand over, each as struct(item = ..., head = ..., closes = [...]). The list is not empty, and each member needs closes.
        base: the base branch of the pull requests.
        repo: the repository that holds the pull requests.
        own: a dict with logins and emails that name the own identity of the run, as {"logins": [...], "emails": [...]}. A commit of a pull request of ours with another address is refused.
        hold: the label that holds a pull request. A member with this label is refused.
        forbid_text: the list of RE2 patterns that no line of the body or of a commit message may match.
        name: the name of the call. It makes the step names unique, so each call of a run needs its own.
    """
    pass


class HostTeardownResult:
    """The fields of the result of host_teardown."""

    down = None
    reason = None


def host_teardown(host: str = None, name: str = None) -> HostTeardownResult:
    """Stop the build host that this chain launched and return down and reason.

    Args:
        host: the name of the host to stop. It is the host that host_up recorded when left out.
        name: the suffix of the name of the step in the record.
    """
    pass


class HostUpResult:
    """The fields of the result of host_up."""

    started = None
    host = None
    deferred = None


def host_up(host: str = None, name: str = None) -> HostUpResult:
    """Launch the build host of the project when it is absent and return started and host. started is true only when this call launched the host. A project with a table of host sizes leaves the launch to the first gate, and the result then has started false and deferred true.

    Args:
        host: the name of a host that build_host of the project declares. The first one is the default.
        name: the suffix of the name of the step in the record.
    """
    pass


class IntegrationPullResult:
    """The fields of the result of integration_pull."""

    number = None
    state = None
    error = None


def integration_pull(base: str, into: str, pr: int = None, title: str = None, failure: str = None, forbid_text: list = None, name: str = None) -> IntegrationPullResult:
    """Find or open the integration pull request of a round, and write its body from the pull requests merged into the round branch. Return number, state and error.

    Args:
        base: the name of the round branch.
        into: the name of the trunk branch that the integration pull request targets.
        pr: the number of the integration pull request. No value finds it, and a round item uses the number that its round recorded.
        title: the title text, where {count} stands for the number of item pull requests merged into the round branch. No value leaves the title as it is.
        failure: "raise" stops the item when the forge refuses a write. "return" gives the cause in the field error.
        forbid_text: the list of RE2 patterns that no title in the body may match. A title that matches is left out.
        name: the suffix of the name of the step in the record.
    """
    pass


class IssueAssigneesResult:
    """The fields of the result of issue_assignees."""

    assignees = None


def issue_assignees(repo: str = None, *, number: int, name: str = None) -> IssueAssigneesResult:
    """Return assignees, the logins that hold an issue. An issue that nobody holds gives an empty list, and a read that fails ends the run.

    Args:
        repo: the repository that holds the issue. It is the repository of the project when left out.
        number: the number of the issue. It is 1 or more.
        name: the suffix of the name of the step in the record.
    """
    pass


class IssueEditResult:
    """The fields of the result of issue_edit."""

    number = None
    changed = None
    labels = None
    milestone = None
    added = None
    removed = None
    old_milestone = None
    error = None


def issue_edit(number: int = None, add: list = None, remove: list = None, milestone: str = None, copy_from: int = None, failure: str = None, forbid_text: list = None, name: str = None) -> IssueEditResult:
    """Add labels, remove labels and set the milestone of an issue or a pull request by its forge number, or of the open pull request of the item, and return number, changed, labels, milestone, added, removed, old_milestone and error. A label or a milestone that is set already writes nothing. A label or a milestone that the repository lacks is refused, and no label is made.

    Args:
        number: the number of the issue or the pull request in the repository of the project. It is the open pull request of the item when left out.
        add: the list of label names to put on. A label that is on already writes nothing. A name is compared without case. A name that the repository has no label of is refused.
        remove: the list of label names to take off. A label that is not on writes nothing. A name is compared without case. A label may not be in add and in remove.
        milestone: the title of the milestone to set, open or closed. A title that no milestone of the repository has is refused. An empty title leaves the milestone alone.
        copy_from: the number of an issue or a pull request in the repository of the project. Its labels are added and its milestone is set, unless milestone is given. No label is removed.
        failure: "raise" ends the run when the edit fails. "return" gives the cause in the field error.
        forbid_text: the list of RE2 patterns that no label to add and no milestone title may match.
        name: the suffix of the name of the step in the record.
    """
    pass


class IssueStateResult:
    """The fields of the result of issue_state."""

    state = None
    found = None
    error = None


def issue_state(number: int, name: str = None) -> IssueStateResult:
    """Read the state of an issue and return state, found and error. State is OPEN or CLOSED. A read that fails gives found false and the cause in error.

    Args:
        number: the number of the issue. It is 1 or more.
        name: the suffix of the name of the step in the record.
    """
    pass


class ItemCommentResult:
    """The fields of the result of item_comment."""

    id = None


def item_comment(id: str, text: str, key: str, forbid_text: list = None, name: str = None) -> ItemCommentResult:
    """Add a comment to an item of the tracker and return the id of the item. In one run, a call with the same key on the same item adds one comment.

    Args:
        id: the id of the item to comment on. It is not empty.
        text: the text of the comment. It is not empty.
        key: the key that makes the call safe to repeat. The engine joins it to the id of the run. It is not empty.
        forbid_text: a list of RE2 patterns. The call fails before it posts when one matches a line of the text.
        name: the suffix of the name of the step in the record.
    """
    pass


class ItemCreateResult:
    """The fields of the result of item_create."""

    id = None
    created = None
    error = None


def item_create(title: str, key: str, body: str = None, parent: str = None, assignee: str = None, severity: str = None, operator: bool = None, failure: str = None, forbid_text: list = None, shared: bool = None, name: str = None) -> ItemCreateResult:
    """File an item in the tracker and return its id, created and error. In one run, a repeat call with the same key returns the same item with created false. With shared true, the key counts across runs.

    Args:
        title: the title of the item. It is not empty.
        key: the key that makes the call safe to repeat. The engine joins it to the id of the run unless shared is true. It is not empty.
        body: the body text of the item.
        parent: the id of the parent item.
        assignee: the login of the person that the item goes to.
        severity: the severity label, one of P0, P1, P2 and P3. No value files the item with no severity.
        operator: true marks the item as one that only the operator resolves. A tracker with no labels refuses it.
        failure: "raise" ends the run when the tracker or forbid_text refuses the item. "return" gives the cause in the field error.
        forbid_text: a list of RE2 patterns. The call refuses the text and files no item when one matches a line of the title or of the body.
        shared: true uses the key as it is, so every run of this engine that gives the same key gets the same item.
        name: the suffix of the name of the step in the record.
    """
    pass


class ItemListResult:
    """The fields of the result of item_list."""

    items = None


def item_list(label: str = None, name: str = None) -> ItemListResult:
    """Return the open items of the project in items, in the order of the tracker. Each item has id, severity, hold, parent, assignee, held_by, title, labels and foreign. held_by is the assignees that are not the account of the tracker.

    Args:
        label: the label that an item must carry. No value lists every open item.
        name: the suffix of the name of the step in the record.
    """
    pass


class ItemReadResult:
    """The fields of the result of item_read."""

    found = None
    id = None
    fields = None
    comments = None
    parent = None
    foreign = None


def item_read(of: str = None, name: str = None) -> ItemReadResult:
    """Return the fields, the comments and the parent of the item of the run, or of its parent. The result has found, id, fields, comments, parent and foreign.

    Args:
        of: "self" reads the item of the run, and "parent" reads its parent. The default is "self".
        name: the suffix of the name of the step in the record.
    """
    pass


class ItemStatusResult:
    """The fields of the result of item_status."""

    id = None
    status = None


def item_status(id: str, status: str, name: str = None) -> ItemStatusResult:
    """Set the status of an item to open, closed or hold, and return its id and status. A call with the status that the item has changes nothing.

    Args:
        id: the id of the item. It is not empty.
        status: the new status: "open", "closed" or "hold".
        name: the suffix of the name of the step in the record.
    """
    pass


class ItemStopResult:
    """The fields of the result of item_stop."""

    recorded = None


def item_stop(step: str, code: int, reason: str, id: str = None, name: str = None) -> ItemStopResult:
    """Record a stop of an item with a step, an exit code and a reason, and return recorded. The run goes on after the call. A stop of the item of the run shows in the result of the run. A stop of another item changes nothing in the result, and recorded is false.

    Args:
        step: the name of the step that shows as the stop in the result of the run. It is not empty.
        code: the exit code of the stop, 1 or more.
        reason: the text that shows as the reason of the stop. It is not empty.
        id: the id of the item to stop. The item of the run is the default. A stop of another item changes nothing in the result of the run.
        name: the suffix of the name of the step in the record.
    """
    pass


def keep_issues(text: str) -> dict:
    """Return the issues of an owner line in the form keep #N, each as #N or owner/repo#N.

    Args:
        text: the owner line that keeps issues, as keep #N.
    """
    pass


class LandingProofResult:
    """The fields of the result of landing_proof."""

    unproven = None


def landing_proof(base: str, start, end, landed: list, name: str = None) -> LandingProofResult:
    """Check on the forge that each landed member is on the base, and return unproven, the members that the forge cannot show there, each with item and reason.

    Args:
        base: the base branch that the members landed on.
        start: the tip of the base before the landing, as a struct with commit and tree, such as the result of base_tip.
        end: the tip of the base after the landing, as a struct with commit and tree.
        landed: the members that landed, each as struct(item = ..., head = ...). An empty list reads nothing.
        name: the suffix of the name of the step in the record.
    """
    pass


class LeaseReleaseResult:
    """The fields of the result of lease_release."""

    released = None


def lease_release(lease: str, name: str = None) -> LeaseReleaseResult:
    """Free a lease that this run holds and return released. A lease that the run does not hold is refused.

    Args:
        lease: the name of the lease that this run holds.
        name: the suffix of the name of the step in the record.
    """
    pass


class LeaseTakeResult:
    """The fields of the result of lease_take."""

    acquired = None


def lease_take(lease: str, timeout: str = None, name: str = None) -> LeaseTakeResult:
    """Take a named lease of the project and hold it across the steps that follow, until lease_release or the end of the run. Return acquired, false when the lease stayed with another run for the whole timeout.

    Args:
        lease: the name of the lease. Two runs of one project that name the same lease never hold it at once. It holds letters, digits, dots, dashes and underscores.
        timeout: how long the call waits for the lease, as a duration text such as "10m". It is above zero. The default is 30m. A call that waits this long returns acquired false.
        name: the suffix of the name of the step in the record.
    """
    pass


class MergeResult:
    """The fields of the result of merge."""

    merged = None
    rejected = None
    deferred = None
    rest = None
    moved = None
    reason = None
    tip = None


def merge(members: list, base: str, repo: str, gate=None, hold: str = None, own: dict = None, forbid_text: list = None, *, name: str) -> MergeResult:
    """Merge the members of one union in landing order and return merged, rejected, deferred, rest, moved, reason and tip. With a gate that this run recorded, it merges only the union that the gate judged.

    Args:
        members: the members of the union in landing order, each as struct(item = ..., head = ...) with the required field closes, a list of issue numbers (closes = [] for none), and the optional fields kept, closing and own_draft. No item appears twice.
        base: the base branch that the members merge into.
        repo: the repository that holds the pull requests.
        gate: the result of a gate call of this run on the union. The call fails when the value is no gate of this run, and when the gate gave no verdict. A gate with a failed step rejects every member and merges none.
        hold: the label that holds a pull request. A member with this label is refused.
        own: a dict with logins and emails that name the own identity of the run, as {"logins": [...], "emails": [...]}.
        forbid_text: the list of RE2 patterns that no line of the body or of a commit message may match.
        name: the name of the call. It makes the step names unique, so each call of a run needs its own.
    """
    pass


class NextPassResult:
    """The fields of the result of next_pass."""

    id = None


def next_pass(held: str = None, seen: int = None, acked: int = None, posted: list = None, name: str = None) -> NextPassResult:
    """Queue the next pass of the round with the loop state that it carries, and return its id. The pass starts when this run ends with no error. Call it once in a run.

    Args:
        held: the text of the item that the loop holds. It reaches the next pass in the held field of round_pass.
        seen: a whole number that reaches the next pass in the seen field of round_pass.
        acked: a whole number that reaches the next pass in the acked field of round_pass.
        posted: a list of text that reaches the next pass in the posted field of round_pass.
        name: the suffix of the name of the step in the record.
    """
    pass


def now() -> dict:
    """Return the time as RFC 3339 text in UTC, with whole seconds. A dry run has a clock of its own, which starts on 2030-01-02."""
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


class PrChecksResult:
    """The fields of the result of pr_checks."""

    number = None
    head = None
    state = None
    moved = None
    total = None
    passed = None
    failed = None
    pending = None
    skipped = None
    missing = None
    checks = None


def pr_checks(pr: int = None, require: list = None, name: str = None) -> PrChecksResult:
    """Read the checks and the commit statuses of the head of the pull request of the item, or of pull request pr, and return number, head, state, moved, total, passed, failed, pending, skipped, missing and checks. The state is "success", "failure" or "pending". A head whose checks are all skipped is pending, unless vars.allow_no_checks is true. The call reads once and never waits. A status that the engine posts has engine true and is not counted. A canceled run of another event than the pull request, such as the push of a tag, is listed and not counted when a pull_request run of the same check passed, or when the forge does not require it and the pull request has a run of its own. A canceled run whose job reached its time limit counts as failed, and so does a canceled run whose annotations cannot be read. A row is the engine's own only when it is a bare commit status with an engine name that the account of the writer role posted. A check run, which names a workflow or a link, never is, whatever its name, and a row with that name from another account counts like any check. Where the project has no writer role or the forge reports no poster, the name alone decides. An item with no pull request is an error.

    Args:
        pr: the number of the pull request. It is the pull request of the item when left out.
        require: the names of the checks that must be present. A name that no check has, or whose checks are all skipped, leaves the state pending, and the result lists it in missing.
        name: the suffix of the name of the step in the record.
    """
    pass


class PrClosingResult:
    """The fields of the result of pr_closing."""

    found = None
    issues = None
    forge = None
    error = None


def pr_closing(item: str = None, pr: int = None, name: str = None) -> PrClosingResult:
    """Return the issues that merging a pull request closes, as found, issues, forge and error. The pull request is the one with number pr, or the pull request of the item.

    Args:
        item: the item whose pull request the call reads. It is the item of the run when both item and pr are left out. Do not pass it with pr.
        pr: the number of the pull request to read. A failed read gives its cause in error. Do not pass it with item.
        name: the suffix of the name of the step in the record.
    """
    pass


class PrCommentResult:
    """The fields of the result of pr_comment."""

    number = None
    error = None


def pr_comment(text: str, key: str, pr: int = None, failure: str = None, forbid_text: list = None, name: str = None) -> PrCommentResult:
    """Add a comment to the pull request of the item, or to pull request pr, and return number and error. The same key in the same run adds one comment.

    Args:
        text: the text of the comment. It is not empty.
        key: the key that makes the call safe to repeat. The engine joins it to the id of the run, so the same key adds one comment within one run.
        pr: the number of the pull request. It is the pull request of the item when left out.
        failure: "raise" ends the run when the post fails. "return" gives the cause in the field error.
        forbid_text: the list of RE2 patterns that no line of the text may match.
        name: the suffix of the name of the step in the record.
    """
    pass


class PrEditResult:
    """The fields of the result of pr_edit."""

    number = None
    changed = None
    title = None
    body = None
    old_title = None
    old_body = None
    error = None


def pr_edit(title: str = None, body: str = None, expect_title: str = None, expect_body: str = None, failure: str = None, forbid_text: list = None, name: str = None) -> PrEditResult:
    """Replace the title, the body or both of the open pull request of the item, and return number, changed, title, body, old_title, old_body and error. A text that is the same on the forge writes nothing, and an expected text that the forge no longer has is refused. A pull request of another account is refused.

    Args:
        title: the new title of the open pull request of the item. An empty title leaves the title alone.
        body: the new body of the open pull request of the item, written as given. An empty body leaves the body alone.
        expect_title: the title that the workflow read. The call is refused when the title on the forge is neither this text nor the new title. It needs title.
        expect_body: the body that the workflow read. The call is refused when the body on the forge is neither this text nor the new body. It needs body. A line ending of CRLF equals LF in the compare.
        failure: "raise" ends the run when the edit fails. "return" gives the cause in the field error.
        forbid_text: the list of RE2 patterns that no line of the title or the body may match.
        name: the suffix of the name of the step in the record.
    """
    pass


class PrFeedbackResult:
    """The fields of the result of pr_feedback."""

    found = None
    number = None
    threads = None
    reviews = None
    omitted = None
    unresolved = None


def pr_feedback(pr: int = None, authors: list = None, bots: bool = None, state: str = None, name: str = None) -> PrFeedbackResult:
    """Read the review threads and the reviews of the pull request of the item, or of pull request pr, and return found, number, threads, reviews, omitted and unresolved. The keywords select the threads.

    Args:
        pr: the number of the pull request. It is the pull request of the item when left out.
        authors: the logins whose threads the call keeps. A thread of a listed login stays when its state fits the state keyword, and a thread of any other login goes.
        bots: true keeps the threads that a bot started, and false drops them. It is true when left out. A list in authors replaces it.
        state: the threads to keep: "unresolved", "resolved" or "all". The call keeps the unresolved threads by default.
        name: the suffix of the name of the step in the record.
    """
    pass


class PrFetchResult:
    """The fields of the result of pr_fetch."""

    head = None


def pr_fetch(pr: int, name: str = None) -> PrFetchResult:
    """Fetch the head of pull request pr from the remote of the project with the hooks off, and return head. The files of the item folder stay as they are. An agent call with edits = False and at = head reads the files of the pull request. A gate and a command with at = head test it. A fork head is read from refs/pull. A pull request that the remote lacks gives an error of the step. A run of an own item fetches only a pull request of the owner. A pull request of another account, or one whose author cannot be read, gives an error and is not fetched.

    Args:
        pr: the number of the pull request whose head the call fetches. It is 1 or more.
        name: the suffix of the name of the step in the record.
    """
    pass


class PrHistoryResult:
    """The fields of the result of pr_history."""

    pulls = None


def pr_history(item: str = None, name: str = None) -> PrHistoryResult:
    """Return pulls, the pull requests of an item in every state, each with its number, title, state, branch, base, merged_at, closing_comment and foreign. A foreign pull request has no title, and no branch other than the branch of the item, and a closing comment from another account is empty, when the run may not hold foreign text. An item with no pull request gives an empty list.

    Args:
        item: the item whose pull requests the call reads. It is the item of the run when left out.
        name: the suffix of the name of the step in the record.
    """
    pass


class PrListResult:
    """The fields of the result of pr_list."""

    pulls = None


def pr_list(base: str = None, name: str = None) -> PrListResult:
    """Return the open pull requests of the project in pulls, in the order of the forge. Each one has number, branch, base, author, draft, title, labels, review_decision, foreign and cross_repository.

    Args:
        base: the base branch of the pull requests. No value lists every open pull request.
        name: the suffix of the name of the step in the record.
    """
    pass


class PrMergedResult:
    """The fields of the result of pr_merged."""

    pulls = None


def pr_merged(base: str, name: str = None) -> PrMergedResult:
    """Return the newest pull requests merged into a base in pulls, at most 500, each with number, base and the issues that it closes with a keyword in closing.

    Args:
        base: the base branch that the pull requests merged into. It is not empty.
        name: the suffix of the name of the step in the record.
    """
    pass


class PrOpenResult:
    """The fields of the result of pr_open."""

    number = None
    created = None
    stack = None


def pr_open(title: str, base: str, body: str = None, parent: str = None, forbid_text: list = None, name: str = None) -> PrOpenResult:
    """Open the draft pull request of the item once and return number, created and stack. A pull request that is open on the branch of the item is not written again.

    Args:
        title: the title of the pull request. It is not empty.
        base: the base branch of the pull request. A parent that has an open pull request replaces it with the branch of the parent.
        body: the body of the pull request, written as given. A pull request that is open keeps its body.
        parent: the id of the item that this item depends on. When its pull request is open, the base is the branch of the parent, and the pull request links into the stack of the parent if the forge has native stacks. A parent that merged links nothing. A parent with no pull request fails the call.
        forbid_text: the list of RE2 patterns that no line of the title or the body may match.
        name: the suffix of the name of the step in the record.
    """
    pass


class PrReadResult:
    """The fields of the result of pr_read."""

    found = None
    number = None
    state = None
    head = None
    draft = None
    labels = None
    author = None
    assignees = None
    reviewers = None
    links = None
    unread = None


def pr_read(id: str = None, name: str = None) -> PrReadResult:
    """Read the pull request of an item and return found, number, state, head, draft, labels, author, assignees, reviewers, links and unread. An item with no pull request gives found false.

    Args:
        id: the id of the item whose pull request the call reads. It is the item of the run when left out.
        name: the suffix of the name of the step in the record.
    """
    pass


class PrReviewResult:
    """The fields of the result of pr_review."""

    number = None
    error = None


def pr_review(head: str, event: str, text: str, key: str, pr: int = None, failure: str = None, forbid_text: list = None, name: str = None) -> PrReviewResult:
    """Post a review on the pull request of the item, or on pull request pr, at the head that the workflow read, and return number and error. The forge posts nothing when the pull request is not open or its head is not head.

    Args:
        head: the full 40-character commit id that the review stands for. The forge posts nothing when the head of the pull request is another.
        event: the kind of review: "approve", "request_changes" or "comment".
        text: the text of the review. It is not empty.
        key: the key that makes the call safe to repeat. The engine joins it to the id of the run, so the same key posts one review within one run.
        pr: the number of the pull request. It is the pull request of the item when left out.
        failure: "raise" ends the run when the post fails. "return" gives the cause in the field error.
        forbid_text: the list of RE2 patterns that no line of the text may match.
        name: the suffix of the name of the step in the record.
    """
    pass


class PrStateResult:
    """The fields of the result of pr_state."""

    state = None


def pr_state(pr: int, name: str = None) -> PrStateResult:
    """Read the state of pull request pr, open or not, and return state: OPEN, CLOSED or MERGED. A read that fails ends the run.

    Args:
        pr: the number of the pull request to read. It is 1 or more.
        name: the suffix of the name of the step in the record.
    """
    pass


class PrTakeResult:
    """The fields of the result of pr_take."""

    code = None
    lines = None
    pr = None


def pr_take(pr: int, me: str, idle: str, grace: str, step: str, name: str = None) -> PrTakeResult:
    """Post a notice on a pull request of another person, or take it after the grace period. Return code, lines and pr, and a refusal ends the item.

    Args:
        pr: the number of the pull request, above 0.
        me: the login that takes the pull request. The take adds it as assignee.
        idle: the hours with no activity after which the pull request counts as idle, as text such as "24".
        grace: the hours to wait after the notice before a take, as text such as "24".
        step: "apply" posts the notice once. "take" takes the pull request when the rules and the grace period allow it.
        name: the suffix of the name of the step in the record.
    """
    pass


class PrThreadResolveResult:
    """The fields of the result of pr_thread_resolve."""

    number = None
    resolved = None
    changed = None
    error = None


def pr_thread_resolve(thread: str, pr: int = None, failure: str = None, name: str = None) -> PrThreadResolveResult:
    """Resolve one review thread of the pull request of the item, or of pull request pr, and return number, resolved, changed and error. A thread that is resolved already changes nothing.

    Args:
        thread: the id of the thread, as pr_feedback gave it. It is not empty.
        pr: the number of the pull request. It is the pull request of the item when left out.
        failure: "raise" ends the run when the resolve fails. "return" gives the cause in the field error.
        name: the suffix of the name of the step in the record.
    """
    pass


class PreflightResult:
    """The fields of the result of preflight."""

    ok = None
    stop = None
    code = None
    reason = None


def preflight(head: str = None, base: str = None, id: str = None, name: str = None, stacked_on: str = None) -> PreflightResult:
    """Read the pull request of the item and return ok, stop, code and reason. A stop is a result and no error. A stop that it finds also ends the item with that code.

    Args:
        head: the full 40-character commit id that the caller expects. A pull request with another head stops with head moved. An empty value checks nothing, and a value of another length is refused.
        base: the base branch that the caller gated against. A pull request that targets another branch stops with base changed. An empty value checks nothing.
        id: the id of the item whose pull request the call reads. It is the item of the run when left out.
        name: the suffix of the name of the step in the record.
        stacked_on: the branch of the open parent of a stacked pull request. A pull request that targets it passes the check of base too, because the forge moves the pull request to base when the parent merges. The call reads it only with base.
    """
    pass


def progress(runs, key: str, name: str = None) -> dict:
    """Read the value that each run that spawn or round_pass returned published under a key, and return a list of structs with item, run, set and value. The call does not wait.

    Args:
        runs: the runs that spawn or round_pass returned in this run. A run that neither call returned fails the call.
        key: the key to read, as publish set it. It has 1 to 64 characters from a-z, 0-9, _, . and -, and starts with a letter or a digit. A key that starts with "beehest." is reserved.
        name: the suffix of the name of the step in the record.
    """
    pass


def publish(key: str, value, name: str = None) -> dict:
    """Set the value of a key of this run and return None. A parent run reads the value with progress. A new value replaces the last one.

    Args:
        key: the key to set. It has 1 to 64 characters from a-z, 0-9, _, . and -, and starts with a letter or a digit. A key that starts with "beehest." is reserved.
        value: the value to publish. It must be JSON-safe and at most 65536 bytes as JSON.
        name: the suffix of the name of the step in the record.
    """
    pass


class PushResult:
    """The fields of the result of push."""

    head = None
    branch = None


def push(branch: str, head: str, expect: str = None, name: str = None) -> PushResult:
    """Push a head of the clone of the project to a branch from the engine, and return head and branch. A branch that is at the head already is no error.

    Args:
        branch: the name of the branch to push to. It is not empty.
        head: the commit of the clone to push. It is not empty.
        expect: the commit that the branch must hold now. The push then carries a lease on it. No value allows a new branch or a fast forward only.
        name: the suffix of the name of the step in the record.
    """
    pass


class PushTagResult:
    """The fields of the result of push_tag."""

    tag = None
    head = None


def push_tag(tag: str, head: str, name: str = None) -> PushTagResult:
    """Push a lightweight tag at a head of the clone of the project from the engine, and return tag and head. The push never moves a tag: a tag that is at the head already is no error, and a tag at another commit stops the step.

    Args:
        tag: the name of the tag to push, with no refs/tags/ prefix. It is not empty. Git refuses a name that is not valid.
        head: the full 40-character commit id of the clone that the tag names, in lower-case hexadecimal.
        name: the suffix of the name of the step in the record.
    """
    pass


class RecvResult:
    """The fields of the result of recv."""

    value = None
    sender = None
    id = None
    timed_out = None


def recv(topic: str, timeout: str, name: str = None) -> RecvResult:
    """Wait for the next message of a topic on the inbox of the run. Return value, sender, id and timed_out, which is true at the deadline.

    Args:
        topic: the topic to wait on. It has 1 to 64 characters from a-z, 0-9, _, . and -, and starts with a letter or a digit. A topic that starts with "beehest." is reserved.
        timeout: a duration text such as "10m". It is above zero. The wait ends with timed_out true at the deadline.
        name: the suffix of the name of the step in the record.
    """
    pass


class RemoteBranchResult:
    """The fields of the result of remote_branch."""

    branch = None
    found = None
    sha = None
    held = None
    unread = None


def remote_branch(id: str = None, name: str = None) -> RemoteBranchResult:
    """Read the branch of an item on the remote and return branch, found, sha, held and unread. held is true when the next run of the item starts with the commits of the branch.

    Args:
        id: the id of the item whose branch the call reads. It is the item of the run when left out.
        name: the suffix of the name of the step in the record.
    """
    pass


class RoundCutResult:
    """The fields of the result of round_cut."""

    lines = None


def round_cut(old: str, new: str, pr: int, trunk: str, name: str = None) -> RoundCutResult:
    """Cut the next round branch at the trunk tip and move the open pull requests of the old branch to it. Return lines, and a refusal ends the item.

    Args:
        old: the name of the old round branch. The open pull requests that target it move to the new branch.
        new: the name of the new round branch, such as round-ii. The text after its last dash is the number of the round and is not empty.
        pr: the number of the integration pull request of the old round. It is above 0, and the cut is refused until it is merged.
        trunk: the name of the trunk branch. The new round branch starts at its tip.
        name: the suffix of the name of the step in the record.
    """
    pass


class RoundLandResult:
    """The fields of the result of round_land."""

    state = None
    branch = None
    source = None
    number = None
    head = None
    base_tip = None
    reason = None


def round_land(pr: int, head: str, base_tip: str, gate=None, name: str = None) -> RoundLandResult:
    """Merge the sync pull request of a round, pinned to the gated head and the base tip that round_sync recorded. Return state, branch, source, number, head, base_tip and reason.

    Args:
        pr: the number of the sync pull request, above 0.
        head: the commit id that the gate ran on. The landing merges only this head.
        base_tip: the tip of the round branch that round_sync recorded. The landing is stale if the branch moved.
        gate: the result of an earlier gate call that passed on head. The landing then posts the gate status on that head. No value posts none.
        name: the suffix of the name of the step in the record.
    """
    pass


class RoundPassResult:
    """The fields of the result of round_pass."""

    round = None
    number = None
    id = None
    held = None
    seen = None
    acked = None
    posted = None
    runs = None


def round_pass(name: str = None) -> RoundPassResult:
    """Read the pass of this run and the open runs of its round. Return round, number, id, held, seen, acked, posted and runs. It runs only in a round item. For a project with a writer entry in credentials, the first pass fails on a base branch that does not require a pull request and the statuses beehest/gate and beehest/review. The first pass also fails on a base branch that does not accept a merge commit.

    Args:
        name: the suffix of the name of the step in the record.
    """
    pass


class RoundSyncResult:
    """The fields of the result of round_sync."""

    state = None
    branch = None
    source = None
    number = None
    head = None
    base_tip = None
    reason = None


def round_sync(base: str, trunk: str, name: str = None) -> RoundSyncResult:
    """Merge the trunk into a sync branch of the round branch and open a draft sync pull request. Return state, branch, source, number, head, base_tip and reason.

    Args:
        base: the name of the round branch.
        trunk: the name of the trunk branch. The call writes nothing when the trunk has no commit that base lacks.
        name: the suffix of the name of the step in the record.
    """
    pass


class RunReadResult:
    """The fields of the result of run_read."""

    runs = None
    free = None


def run_read(items: list, name: str = None) -> RunReadResult:
    """Return the last run of each item in runs, in the order asked, and the number of free slots of the items queue in free.

    Args:
        items: the list of item ids to read.
        name: the suffix of the name of the step in the record.
    """
    pass


def sandbox(network: list = None) -> dict:
    """Make the sandbox value for the sandbox keyword of a command step.

    Args:
        network: the list of hosts that the program may reach.
    """
    pass


class SendResult:
    """The fields of the result of send."""

    id = None


def send(to, topic: str, value, name: str = None) -> SendResult:
    """Put a message on the inbox of the parent run, of a run that spawn or round_pass returned, or of the open run of an item. Return the id of the message.

    Args:
        to: the receiver: "parent", "item:<id>" with the id of an item, or a run that spawn or round_pass returned.
        topic: the topic of the message. It has 1 to 64 characters from a-z, 0-9, _, . and -, and starts with a letter or a digit. A topic that starts with "beehest." is reserved.
        value: the value of the message. It must be JSON-safe and at most 65536 bytes as JSON.
        name: the suffix of the name of the step in the record.
    """
    pass


class SleepResult:
    """The fields of the result of sleep."""

    slept = None


def sleep(duration: str, name: str = None) -> SleepResult:
    """Pause the run for the duration and return a struct with slept, the seconds that this run slept.

    Args:
        duration: how long the run sleeps, as a duration text such as "90s". It is above zero.
        name: the suffix of the name of the step in the record.
    """
    pass


class SpawnResult:
    """The fields of the result of spawn."""

    runs = None


def spawn(items: list, entry: str = None, base: str = None, name: str = None, retries: int = None, on_open: str = None, again: bool = None) -> SpawnResult:
    """Start the items as runs of the same workflow file and return runs, a list of structs with item and run. Each run calls the entry function with its item.

    Args:
        items: the ids of the items to start, as a list of text. Each item is in the list once, and the item of this run is not in it.
        entry: the function of the workflow file that each run calls with its item. The call uses "main" when left out.
        base: the branch at which the worktree of each run is cut. The call uses the base of the round item when left out. For a round item it must equal the base of the round.
        name: the suffix of the name of the step in the record.
        retries: the number of times that gather or first_of starts a run again after it fails, from 0 to 10. A run that was canceled by hand is not started again. The call uses 0 when left out.
        on_open: what the call does with an item that has an open run. "join" fails the call, except that a resumed run goes on with an open run that it spawned itself. "replace" cancels the open run with its children and starts the next attempt. The call uses "join" when left out.
        again: with true, an item whose last run succeeded starts its next attempt, and with false the call reuses that run and starts nothing. Use true for an item that a queue read as ready. The call uses false when left out.
    """
    pass


class StreamResult:
    """The fields of the result of stream."""

    entries = None
    next = None
    ended = None


def stream(run, after: str = None, *, timeout: str, name: str = None) -> StreamResult:
    """Return the entries of the agent stream of a run that spawn or round_pass returned after a cursor, in entries, with next and ended. The call waits up to the timeout for a new entry.

    Args:
        run: a run that spawn or round_pass returned in this run.
        after: the next of an earlier call. The empty text starts at the first entry.
        timeout: a duration text such as "5s". It is above zero. The call waits at most this long for a new entry.
        name: the suffix of the name of the step in the record.
    """
    pass


def struct(**kwargs) -> dict:
    """Make a struct from any keywords."""
    pass


class WaitResult:
    """The fields of the result of wait."""

    answer = None
    answers = None
    timed_out = None
    verified = None


def wait(question: str = None, timeout: str = None, to: list = None, quorum: int = 1, choices: list = None, remind: list = None, name: str = None, schema=None, holds: str = None, via: int = None) -> WaitResult:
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


class WriteResult:
    """The fields of the result of write."""

    stdout = None
    stderr = None
    rc = None
    key = None
    skipped = None
    attempts = None


def write(run: list, read_back: list = None, undo: list = None, stdin: str = None, env: dict = None, timeout: str = None, name: str = None, retries: int = 0, backoff: str = None) -> WriteResult:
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
