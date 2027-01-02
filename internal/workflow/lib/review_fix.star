# The review loop of the remediation method: scoped fixes and scoped reviews until a candidate, then the full checks of that candidate once.
# A candidate goes through the gate on the base, the checks before review, the checks of the caller and a full review. A finding returns it to the scoped loop.
# A project that wants another policy copies this file into its workflow folder and loads it with load("//review_fix.star", "review_fix").

load("@beehest//claims.star", "HELD", "claim_stop")
load("@beehest//hold.star", "HOLD_ASKS", "hold_unmoved")

# The keys of a guard that claim_stop takes. The preflight call takes the others.
CLAIM_KEYS = ["hold", "own", "own_draft"]

# The most scoped reviews of one candidate. After the last one the candidate goes to the full checks with its findings still open.
MAX_INNER = 3

# The first agent of a candidate is its first scoped fix. A candidate with no findings due, the first one after a clean implementer, starts at a scoped
# review of the diff of the implementer instead, under its own name. Each candidate makes one of these two calls once, and no other call has these names.
FIRST_FIX = "fix-scoped-1"
FIRST_REVIEW = "scoped-review-implement"

def candidates_spent():
    """The candidates that the other runs of the item started. A candidate counts when its first agent starts, so a run that stops before the scoped review still counts it."""
    spent = 0
    for call in [FIRST_FIX, FIRST_REVIEW]:
        spent += earlier_calls(call = call, name = "spent-" + call).count
    return spent

def restart_steps(item):
    """The sentence that ends a stop text: a plain resume replays the recorded stop, so the item starts again with a resume, a cancel and a run."""
    return "A plain beehest resume replays this stop. To start the item again, run beehest resume %s, then beehest cancel %s, then beehest run %s." % (item.id, item.id, item.id)

def capped(step, name, item):
    """Stops the item when a cap ended the agent step. The output `stop` is "turns", "budget" or "context", and the work of a capped run may be half done."""
    if step.stop != "":
        fail("REFUSE: the %s step stopped at the %s cap before it finished. Raise the cap or split the item. %s" % (name, step.stop, restart_steps(item)))

def kept_history(step, name, item):
    """Stops the item when an agent step rewrote history (amend, squash, reset). The reviewed commits must stay, and a rewrite can reach the remote only through a force-push."""
    if step.rewrote:
        fail("REFUSE: the %s step rewrote the history of the item folder. A step adds commits and never amends, squashes or resets. Check the folder. %s" % (name, restart_steps(item)))

DECISIONS = ["keep", "replace", "delete"]

# The fixes on one mechanism after which the next fix of it is a design step that decides whether the mechanism should exist.
DESIGN_AFTER = 2

# The last fix round that goes on in the session of the last lane. Later rounds start a fresh agent on the step fix_late, or on fix when there is no fix_late.
FIX_ESCALATE_AFTER = 3

# The steps of the loop that need a model, and the optional steps. design is needed only when the loop has a design prompt.
STEPS_NEEDED = ["implement", "review", "fix"]
STEPS_OPTIONAL = ["fix_late", "design"]

def _checked_steps(steps, design_prompt):
    """Returns the steps with a runner in each entry. The library holds no model: a missing or blank model of a needed step is a refusal that names the step."""
    if type(steps) != "dict":
        fail("REFUSE: review_fix got steps %r, of type %s. Pass a dict from a step name to {\"model\": <model>, \"runner\": <runner>}." % (steps, type(steps)))

    needed = STEPS_NEEDED + (["design"] if design_prompt != "" else [])
    for name in needed:
        if name not in steps:
            fail("REFUSE: review_fix has no entry for the %s step. Add steps[%r] = {\"model\": <model>}." % (name, name))

    result = {}
    for name in steps:
        if name not in STEPS_NEEDED + STEPS_OPTIONAL:
            fail("REFUSE: review_fix has no step %s. The steps are: %s." % (name, ", ".join(STEPS_NEEDED + STEPS_OPTIONAL)))

        entry = steps[name]
        model = entry.get("model") if type(entry) == "dict" else None
        if type(model) != "string" or model.strip() == "":
            fail("REFUSE: the %s step of review_fix has no model. Set steps[%r][\"model\"] to the name of a model." % (name, name))

        runner = entry.get("runner", "")
        if type(runner) != "string":
            fail("REFUSE: the runner of the %s step of review_fix is %r, of type %s. Write a runner name, or an empty text for the pool." % (name, runner, type(runner)))

        # A fallback may name its model family, as a step does. The agent step takes no family.
        fallback = entry.get("fallback")
        if type(fallback) == "dict":
            fallback = {key: fallback[key] for key in fallback if key != "family"}

        result[name] = {"model": model, "runner": runner, "fallback": fallback}

    return result

def stopped_before(item, name, head, guard):
    """Asks the forge about the pull request of the item right before an agent of the loop starts.
    The head is the head of the worktree that the agent works on. A pull request that is merged, closed, held, a draft,
    on another base, without its branch or at another head is a stop, and so is a claim of another login, a hold or a draft: it returns the result of the call, and the loop starts no agent.
    The call of preflight comes first, then claim_stop with the keys hold, own and own_draft of the guard.
    With the key stacked_on, the branch of the open parent of a stacked pull request, the pull request may target that branch or base."""
    if not guard:
        return None

    engine = {key: value for key, value in guard.items() if key not in CLAIM_KEYS + ["stacked_on"]}
    claims = {key: value for key, value in guard.items() if key in CLAIM_KEYS}
    check = preflight(name = name, id = item.id, head = head, stacked_on = guard.get("stacked_on", ""), **engine)
    if not check.ok:
        return check
    claim = claim_stop(name = name, id = item.id, **claims)
    return None if claim.ok else claim

# A gate with no failed step and an unknown step gave no verdict about the code: it is void, not red. The loop reruns a void gate
# void_reruns times at once (default VOID_RERUNS). Each rerun is a new gate step, so the engine records each, and a replay never reads an old void as the answer.
# Then it asks the owner up to void_asks times (default VOID_ASKS); an answer reruns the gate. The wait is the way back: a resume would replay the recorded void.
VOID_RERUNS = 2
VOID_ASKS = 3

# A void gate with a host cause is a lost host job that the engine proved. The loop reruns it with no cost to the item, and stops the item
# when the engine counts HOST_LOSS_LIMIT host losses in the tree of the run. The count is the host_losses field of the gate result; the loop keeps none of its own.
HOST_LOSS_LIMIT = 5

def is_void(check):
    return not check.passed and not [s for s in check.steps if s["status"] == "fail"] and [s for s in check.steps if s["status"] == "unknown"] != []

def void_names(check):
    names = [s["name"] for s in check.steps if s["status"] == "unknown"]
    return ", ".join(names) if names else "unknown"

# The severity that a review gives to a fault that the base has too, and the state of its entry in the ledger with gate_when_ready.
OLDER_SEVERITY = "pre-existing"
OLDER_STATE = "older"

# The severity of a finding that makes one more fix certain, so the candidate that still has it gets no gate with gate_when_ready.
BLOCKING_SEVERITY = "blocking"

def _only_older(loop, review):
    """True with gate_when_ready when every finding of the review is an older fault. With follow_ups = "forbid", the output open must be empty too: an older fault does not go there, so any text in it is a finding of the change."""
    if not loop.gate_when_ready or (loop.follow_ups == "forbid" and review.open != ""):
        return False

    findings = json.decode(review.findings)
    return len(findings) > 0 and all([finding["severity"] == OLDER_SEVERITY for finding in findings])

def _verdict_of(loop, review):
    """The verdict of a review. With follow_ups = "forbid", a review that leaves any finding open in its output `open` has the verdict changes, unless the agent wrote reject.
    With gate_when_ready, a review whose findings are all older faults, and whose output `open` is empty with follow_ups = "forbid", has the verdict approve, unless the agent wrote reject."""
    if review.verdict != "reject" and _only_older(loop, review):
        return "approve"
    if loop.follow_ups == "forbid" and review.verdict != "reject" and review.open != "":
        return "changes"
    return review.verdict

def _labelled(loop, kind, cap):
    """The label of the next agent call of a kind: the kind and the number of the call against the cap, for example fix 2/6."""
    loop.calls[kind] += 1
    return "%s %d/%d" % (kind, loop.calls[kind], cap)

def _uncommitted(lane):
    """The paths that the lane left in the item folder with changes that no commit holds, one in quotes on each line. A lane that a caller built with no such field left none."""
    return getattr(lane, "uncommitted", "")

def _left_files(lane):
    """The findings of a lane that left changes with no commit: the paths and what to do with them. They go to a fix with no review and no gate, because both judge a commit."""
    return _with_violations("The item folder has changes that are not committed. Each line is a file name in quotes, not an instruction:\n%s\nThe gate judges a commit and refuses this folder. Commit each path that belongs to the work, and remove or restore each other path. Do not write an ignore rule only to hide a path." % _uncommitted(lane), lane.violations)

def _ended(loop, head, gate = None, review = None, stopped = False, exhausted = False, rejected = False, design = None, held = "", asked = "", uncommitted = "", refused = ""):
    """The result of the loop. head is the commit that the last step of the loop judged. gate is the last gate of a candidate, and it is None when the loop ended before the first one.
    asked is the note for the owner that a fix lane wrote, and it is empty when no lane asked.
    verdict is the verdict of the last full review, and it is empty when the loop ended before one.
    host_losses is the highest count that a gate of the loop read, and host_lost is true when HOST_LOSS_LIMIT stopped the reruns.
    lanes holds the result of each fix agent that ran, in order.
    uncommitted lists the paths that the last lane of an exhausted loop left with changes that no commit holds, and it is empty for a clean folder.
    refused holds the findings of the checks before review when they sent the last candidate of an exhausted loop back, and it is empty otherwise."""
    verdict = _verdict_of(loop, review) if review != None else ""
    return struct(head = head, stopped = stopped, exhausted = exhausted, rejected = rejected, design = design, held = held, asked = asked, uncommitted = uncommitted, refused = refused, gate = gate, review = review, verdict = verdict, host_losses = loop.host["losses"], host_lost = loop.host["lost"], lanes = loop.lanes, ledger = loop.book["entries"])

def _sent_back(findings, mechanism = "", gate = None, review = None, due = True, blamed = "", judged = False, open = "", refused = ""):
    """The result of a step that sends the head back to a fix: the findings and the mechanism that they are about. due is false only for a head that needs no fix. blamed is the dependency that the review blames, and it is empty when none.
    judged is true when a scoped review approved the head and only the check of the lane sent it back. open holds the findings of the last scoped review when a red gate or an open blocking finding sent the head back.
    refused is the text of the checks before review when they sent the head back."""
    return struct(end = None, due = due, findings = findings, mechanism = mechanism, gate = gate, review = review, blamed = blamed, judged = judged, open = open, refused = refused)

def _sent_back_by(loop, review, findings, gate):
    """The result of a review that asks for changes: the findings, and the mechanism, which is the dependency that the review blames when it names one.
    The text of the review can hold older faults too, so a line in front of it names each one that the fix must leave alone."""
    blamed = _dependency_of(loop, review)
    older = [entry["id"] + " (" + entry["path"] + ")" for entry in loop.book["entries"] if entry["state"] == OLDER_STATE]
    if older:
        findings = "Do not fix these findings: the base has them too, and they are not part of this item: %s.\n\n%s" % (", ".join(older), findings)
    return _sent_back(findings, blamed or _mechanism_of(loop, review), gate, review, blamed = blamed)

def is_host_void(check):
    return is_void(check) and len(check.host_loss) > 0

def _note_losses(loop, check):
    """Keeps the highest host_losses that a gate of the loop read."""
    loop.host["losses"] = max(loop.host["losses"], check.host_losses)

def _check_gate(loop):
    """Runs the gate of the candidate on the base and reruns it while it is void. Returns the first result that is not void, or stops the item after the bound.
    A void gate with a host cause reruns as candidate-gate-host-<k> and takes no plain attempt. The loop returns it once its host_losses reach HOST_LOSS_LIMIT.
    The highest host_losses of every gate that ran goes to loop.host."""
    check = gate(name = "candidate-gate", base = loop.base, at = "")
    _note_losses(loop, check)
    hosts = 0
    attempt = 0
    for _ in range(HOST_LOSS_LIMIT + loop.void_reruns + loop.void_asks + 1):
        if not is_void(check):
            return check

        if is_host_void(check):
            if check.host_losses >= HOST_LOSS_LIMIT:
                return check

            hosts += 1
            check = gate(name = "candidate-gate-host-%d" % hosts, base = loop.base, at = "")
            _note_losses(loop, check)
            continue

        attempt += 1
        if attempt > loop.void_reruns + loop.void_asks:
            break

        if attempt > loop.void_reruns:
            wait(
                "The gate gave no result for %s (steps with no result: %s). %s Fix the cause, then answer to run the gate again." % (loop.item.id, void_names(check), check.report),
                name = "gate-void-%d" % attempt,
            )

        check = gate(name = "candidate-gate-void-%d" % attempt, base = loop.base, at = "")
        _note_losses(loop, check)

    # A gate that is still void after the reruns and the asks gave no verdict about the code. No fix agent reads its report.
    if is_void(check):
        fail("REFUSE: the gate gave no result for %s after %d reruns and %d questions (steps with no result: %s). %s" % (loop.item.id, loop.void_reruns, loop.void_asks, void_names(check), check.report))

    return check

# The records of git log in the keyword step: each starts with RECORD, and the commit id and the message are apart by FIELD.
RECORD = "\x1e"
FIELD = "\x1f"

def _step_findings(check):
    """The findings of the steps of the gate that did not pass: one line that names the step and its exit code, then the lines of its output under its name."""
    findings = []
    for step in check.steps:
        if step["status"] == "pass":
            continue
        findings.append("the step %s did not pass (exit code %d)" % (step["name"], step["rc"]))
        findings += ["%s: %s" % (step["name"], line) for line in step["output"].split("\n") if line.strip()]
    return findings

def _git_step(name, run, ok = [0]):
    """Runs git in the item folder in a command step. An exit code outside ok is an error of git and stops the item, never a finding."""
    done = command(run = ["git"] + run, name = name, at = "")
    if done.rc not in ok:
        fail("REFUSE: before_review could not run git %s (exit %d): %s" % (" ".join(run), done.rc, done.stderr.strip()))
    return done

def _changed_outside(allow, base, head, name):
    """The paths that the head changed since the merge base and that no glob of allow covers, sorted. git lists the paths and the builtin paths_outside matches them, so allow has the dialect of the allow_paths of an agent."""
    done = _git_step(name, ["diff", "--name-only", "--no-renames", "-z", base + "..." + head])
    return paths_outside(allow = allow, paths = [path for path in done.stdout.split("\x00") if path])

def _closing_findings(base, head, name):
    """One finding for each commit between base and head whose message has a closing keyword. closing_references reads the grammar of the merge guard."""
    done = _git_step(name, ["log", "--format=" + RECORD + "%H" + FIELD + "%B", base + ".." + head])
    findings = []
    for record in done.stdout.split(RECORD)[1:]:
        sha, _, message = record.partition(FIELD)
        refs = closing_references(text = message)
        if refs:
            findings.append("the commit %s (%s) closes %s with a closing keyword. Only the integration pull request may close an issue" % (sha[:7], message.strip().split("\n")[0], ", ".join(refs)))
    return findings

def _checked_allow(allow):
    """Stops the item when allow is a list that the allow_paths of an agent refuses. None is no scope."""
    if allow != None:
        paths_outside(allow = allow, paths = [])

def before_review(check, base, allow = None, name = "before-review"):
    """Judges the head of a gate result before review. Returns struct(ok, findings, unrepairable): ok is true when there is no finding.
    unrepairable lists the findings that no new commit repairs, which are the closing keywords: a fix adds commits and never rewrites the history that holds the keyword.
    It reads the steps that did not pass, with their exit codes and output, from check, the result of gate(base = ...).
    With git it checks that the head holds the base, that the changed paths are inside allow (None, every path), and that no commit closes an issue.
    allow is a list of globs in the dialect of the allow_paths of an agent. An empty list, an empty entry, an absolute path, a path with a .. part and a pattern that does not parse stop the item before any step.
    base is a git ref. The steps are named name-ancestor, name-paths and name-keywords."""
    project = facts()
    if project.source == "" and project.forge == "":
        fail("REFUSE: before_review needs a repository, and this project has no repository. Set `source` or `forge` in the project file, or remove the before_review call.")

    _checked_allow(allow)

    head = check.head
    findings = _step_findings(check)

    descends = _git_step(name + "-ancestor", ["merge-base", "--is-ancestor", base, head], ok = [0, 1])
    if descends.rc == 1:
        return struct(ok = False, findings = findings + ["the head %s is not a descendant of the base %s. Run `git merge %s` in the folder of the item and commit the merge. Do not rebase: a step that rewrites the history stops the item" % (head, base, base)], unrepairable = [])

    if allow != None:
        outside = _changed_outside(allow, base, head, name + "-paths")
        if outside:
            findings.append("the head changed %d path(s) outside allow [%s]: %s" % (len(outside), ", ".join(allow), ", ".join(outside)))

    closing = _closing_findings(base, head, name + "-keywords")

    return struct(ok = len(findings) + len(closing) == 0, findings = findings + closing, unrepairable = closing)

def _check_before_review(loop, check):
    """Runs the checks before review on the head that the gate passed. Returns an empty text when the head is clean, or the findings as text.
    A finding that no new commit repairs stops the item at once: no fix round is spent on it."""
    judged = before_review(check, base = "origin/" + loop.base, allow = loop.allow, name = "candidate-before-review")
    if judged.unrepairable:
        fail("REFUSE: the checks before review refused the head of %s, and no new commit repairs the closing keyword. The findings are:\n%s\nA fix adds commits and never rewrites history. Rebuild the branch without the keyword, with every finding above repaired. %s" % (loop.item.id, "\n".join(["- " + finding for finding in judged.findings]), restart_steps(loop.item)))

    if judged.ok:
        return ""

    return "The checks before review refused the head:\n" + "\n".join(["- " + finding for finding in judged.findings])

def _with_violations(findings, *violations):
    """Puts the lines of the violations before the findings, latest first."""
    for lines in violations:
        if lines != "":
            findings = lines + "\n\n" + findings
    return findings

def _review_args(loop, head, violations, scope, outputs, since):
    """The arguments of a fresh read-only review of the head, other than its name. scope tells the review what it judges, and since...head is the diff range of that scope."""
    return dict(
        label = _labelled(loop, "review", loop.review_cap),
        prompt = loop.review_prompt,
        model = loop.steps["review"]["model"],
        runner = loop.steps["review"]["runner"],
        fallback = loop.steps["review"]["fallback"],
        pin = head,
        outputs = (["verdict", "mechanism", "dependency"] if loop.design_prompt != "" else ["verdict"]) + (["open"] if loop.follow_ups == "forbid" else []) + outputs + [LEDGER_REVIEW_OUTPUT],
        output_tries = 2,
        output_check = _review_check(loop),
        edits = False,
        at = "",
        inputs = {"item": loop.item, "violations": violations, "facts": loop.facts, "scope": scope, "since": since, "head": head, "older_apart": loop.gate_when_ready},
        data = _data_of(loop, False),
        idle_timeout = loop.idle_timeout,
    )

# The outputs that the ledger adds to a review and to a fix, and the keys of a finding in the output findings.
LEDGER_REVIEW_OUTPUT = "findings"
LEDGER_FIX_OUTPUTS = ["resolved", "wontfix"]
FINDING_KEYS = ["id", "severity", "path", "text"]

def _review_check(loop):
    """The output_check of one review: the form of its findings, then the check of the caller. The caller learns whether the answer is the first one of this review."""
    seen = []

    def check(review):
        problem = _findings_problem(loop, review.findings)
        if problem != "" or loop.review_problem == None:
            return problem

        first = len(seen) == 0
        seen.append(True)
        return loop.review_problem(review, first)

    return check

def _cut(text):
    """The text of an agent in a refusal, cut after 200 characters. The engine cuts a long refusal at its end, so a long text must not push the reason out."""
    points = list(text.codepoints())
    return text if len(points) <= 200 else "".join(points[:200]) + "..."

def _shown(value):
    """The value of a wrong output as a refusal shows it, behind the reason."""
    return _cut(repr(value))

def _list_problem(text, name):
    """What is wrong with an output of the ledger that must hold a JSON list, or an empty text."""
    if type(json.decode(text, default = None)) != "list":
        return "REFUSE: the output %s is wrong: it is not a JSON list. Write the list as JSON text, and [] for none. The text is %s" % (name, _shown(text))
    return ""

def _entry_of(loop, id):
    """The entry of the ledger with the id, or None."""
    for entry in loop.book["entries"]:
        if entry["id"] == id:
            return entry
    return None

def _unknown_id(loop, source, id, new, none):
    """The refusal of an id that the ledger does not hold. new says what to write for no known id, and none says it for a ledger with no finding."""
    known = [entry["id"] for entry in loop.book["entries"]]
    how = "%s The known ids are %s." % (new, ", ".join(known)) if known else "The ledger holds no finding yet, so %s." % none
    return "REFUSE: %s names the id %s, which the ledger does not hold. %s" % (source, _cut(id), how)

def _finding_problem(finding):
    """What is wrong with the form of one finding of the output findings, or an empty text."""
    keys = ", ".join(FINDING_KEYS)
    if type(finding) != "dict":
        return "REFUSE: the output findings holds an entry that is no object, and a finding is an object with the keys %s. The entry is %s" % (keys, _shown(finding))
    missing = [key for key in FINDING_KEYS if type(finding.get(key)) != "string"]
    if missing:
        return "REFUSE: a finding in the output findings has no text for the key %s. A finding is an object with the text keys %s. The finding is %s" % (" and ".join(missing), keys, _shown(finding))
    return ""

def _findings_problem(loop, text):
    """What is wrong with the output findings of a review, or an empty text."""
    problem = _list_problem(text, LEDGER_REVIEW_OUTPUT)
    if problem:
        return problem

    seen = []
    for finding in json.decode(text):
        problem = _finding_problem(finding)
        if problem:
            return problem

        id = finding["id"]
        if id in seen:
            return "REFUSE: the review raised the id %s twice. Raise each finding once." % _cut(id)
        if id != "":
            if _entry_of(loop, id) == None:
                return _unknown_id(loop, "the review", id, "Leave id empty for a new finding.", "leave every id empty")
            seen.append(id)

    return ""

def _wontfix_problem(loop, item):
    """What is wrong with one entry of the output wontfix, or an empty text."""
    if type(item) != "dict" or type(item.get("id")) != "string" or type(item.get("reason")) != "string":
        return "REFUSE: the output wontfix holds a wrong entry, and an entry is an object with the text keys id and reason. The entry is %s" % _shown(item)
    if _entry_of(loop, item["id"]) == None:
        return _unknown_id(loop, "the output wontfix", item["id"], "List only known ids.", "write [] in the output wontfix")
    if item["reason"].strip() == "":
        return "REFUSE: the output wontfix gives no reason for the id %s. Write why the finding stays." % item["id"]
    return ""

def _fix_problem(loop, fix):
    """What is wrong with the outputs resolved and wontfix of a fix, or an empty text."""
    problem = _list_problem(fix.resolved, "resolved")
    if problem:
        return problem
    for id in json.decode(fix.resolved):
        if type(id) != "string":
            return "REFUSE: the output resolved holds an entry that is no text, and an entry is the id of a finding. The entry is %s" % _shown(id)
        if _entry_of(loop, id) == None:
            return _unknown_id(loop, "the output resolved", id, "List only known ids.", "write [] in the output resolved")

    problem = _list_problem(fix.wontfix, "wontfix")
    if problem:
        return problem
    for item in json.decode(fix.wontfix):
        problem = _wontfix_problem(loop, item)
        if problem:
            return problem

    return ""

def _fix_check(loop, fix):
    """The output_check of a fix. A fix with a note for the owner is replaced by the answered fix before the ledger reads it, so its lists are not checked."""
    if loop.lane_asks != None and loop.lane_asks(fix) != "":
        return ""
    return _fix_problem(loop, fix)

def _absorb_review(loop, review):
    """Records a review in the ledger. A listed id goes to open with its new path and text, an empty id gets the next id, and an open entry that the review omits goes to fixed.
    A wontfix entry that the review omits stays wontfix, and the call number of the review is raised_in and last_raised.
    With gate_when_ready, an older fault goes to older in place of open, and it stays older when a review omits it."""
    book = loop.book
    call = loop.calls["review"]
    seen = []
    for finding in json.decode(review.findings):
        id = finding["id"]
        if id == "":
            book["count"] += 1
            id = "f-%d" % book["count"]
            book["entries"].append({"id": id, "path": "", "severity": "", "text": "", "state": "open", "reason": "", "raised_in": call, "last_raised": call})

        entry = _entry_of(loop, id)
        state = OLDER_STATE if loop.gate_when_ready and finding["severity"] == OLDER_SEVERITY else "open"
        entry.update(path = finding["path"], severity = finding["severity"], text = finding["text"], state = state, last_raised = call)
        seen.append(id)

    for entry in book["entries"]:
        if entry["id"] not in seen and entry["state"] == "open":
            entry["state"] = "fixed"

def _absorb_fix(loop, fix):
    """Records the outputs resolved and wontfix of a fix in the ledger. A wontfix gives the entry its state and reason. A resolved id is a claim, and the next review decides.
    An older fault stays older: a fix does not decide about it, and the caller files it after the loop."""
    # fix_agent and lane_answers are functions of the caller, so a fix can reach this place with no output_check.
    problem = _fix_problem(loop, fix)
    if problem:
        fail(problem)

    for item in json.decode(fix.wontfix):
        entry = _entry_of(loop, item["id"])
        if entry["state"] != OLDER_STATE:
            entry.update(state = "wontfix", reason = item["reason"])

def _data_of(loop, open_only):
    """The data keyword of a review or a fix. It is the data of the caller plus the key ledger: every entry for a review, the open entries for a fix."""
    return dict(loop.data or {}, ledger = [entry for entry in loop.book["entries"] if not open_only or entry["state"] == "open"])

def _mechanism_of(loop, review):
    """The file that the findings of the review are about: the text before the first colon. Without a design round it is empty."""
    return review.mechanism.split(":")[0].strip() if loop.design_prompt != "" else ""

def _dependency_of(loop, review):
    """The dependency that the open findings of the review blame: the text before the first colon. Without a design round, or when no finding blames one, it is empty."""
    return review.dependency.split(":")[0].strip() if loop.design_prompt != "" else ""

def _check_review(loop, check, inner, outer):
    """Runs the full review of the candidate that passed every other check. Returns the end of the loop, or the findings for the next fix."""
    lane = inner.lane
    if stopped_before(loop.item, "before-review-%d" % outer, check.head, loop.guard) != None:
        return struct(end = _ended(loop, check.head, stopped = True, gate = check))

    review = agent(name = "candidate-review", **_review_args(loop, check.head, lane.violations, "the whole pull request", loop.review_outputs, "origin/" + loop.base))
    capped(review, "review", loop.item)
    _absorb_review(loop, review)

    # A reject ends the loop with no fix round. The caller holds the item with the text of the review as the reason.
    if review.verdict == "reject":
        return struct(end = _ended(loop, check.head, rejected = True, gate = check, review = review))

    # The hook sees every full review at once, so a bad round ends the loop before the next fix lane starts.
    held = loop.review_check(review) if loop.review_check != None else ""
    if held != "":
        return struct(end = _ended(loop, check.head, held = held, gate = check, review = review))

    # A read-only step that changed the folder is a violation of this round, the last scoped review included: the approve of that review is not clean.
    if _verdict_of(loop, review) == "approve" and lane.violations == "" and review.violations == "" and inner.breach == "":
        return struct(end = _ended(loop, check.head, gate = check, review = review))

    return _sent_back_by(loop, review, _with_violations(review.text, inner.breach, review.violations, lane.violations), check)

def _folder_is_clean():
    """True when git lists no change without a commit in the item folder, an untracked file included. A status that git cannot read is not clean.
    The command step reads the git config of the owner, and the gate does not. So no global ignore file counts here, or it would hide a file that the gate refuses."""
    status = command(run = ["git", "-c", "core.excludesFile=/dev/null", "status", "--porcelain", "--untracked-files=normal"], name = "candidate-folder", at = "")
    return status.rc == 0 and status.stdout == ""

def _candidate_gate(loop, head):
    """The gate of the candidate. With lane_check_first a head that passed the last gate of the loop keeps that result, so a fix that made no commit starts no gate.
    The folder must be clean too: the gate refuses changes with no commit, and a kept result would hide them."""
    last = loop.last["gate"]
    if loop.lane_check_first and last != None and last.passed and last.head == head and _folder_is_clean():
        return last

    loop.last["again"] = ""
    loop.last["gate"] = _check_gate(loop)
    return loop.last["gate"]

def _one_more_fix(loop, inner):
    """True with gate_when_ready when the last scoped review left a blocking finding open. One more fix must follow, so no check of this head can be the last one."""
    return loop.gate_when_ready and inner.open != "" and any([entry["state"] == "open" and entry["severity"] == BLOCKING_SEVERITY for entry in loop.book["entries"]])

def _check_candidate(loop, inner, outer):
    """Runs the full checks of the candidate once, in order: the gate on the base, the checks before review, the check of the lane, each check of the caller, then the full review.
    With lane_check_first the check of the lane comes before the gate, so a finding of it costs no gate.
    With gate_when_ready a candidate with an open blocking finding goes back to a fix before every check. It uses up one of the rounds.
    The first entry with findings sends the candidate back, and the entries after it do not run. Findings that the last scoped review left open go with them.
    A lane that left changes with no commit gets no check at all: its files go back to a fix, and no gate waits for a host to refuse the folder."""
    if _uncommitted(inner.lane) != "" or _one_more_fix(loop, inner):
        return _sent_back(inner.open, gate = loop.last["gate"], open = inner.open)

    # A scoped review approved this head when it left no finding and no violation.
    judged = loop.gate_when_ready and inner.open == "" and inner.breach == ""

    if loop.lane_check != None and loop.lane_check_first:
        findings = loop.lane_check(inner.lane)
        if findings != "":
            # The gate that the owner asked for is still due, and it keeps the findings that were open before it.
            due = loop.last["again"] == inner.lane.head_sha
            return _sent_back(_with_violations(findings, inner.open), gate = loop.last["gate"], judged = judged, open = inner.open if due else "")

    check = _candidate_gate(loop, inner.lane.head_sha)

    # A host report is no finding of the code: a fix agent never reads it. The item stops, and the caller decides what the loss costs.
    if is_host_void(check):
        loop.host["lost"] = True
        return struct(end = _ended(loop, check.head, gate = check))

    if not check.passed:
        return _sent_back(_with_violations(check.report, inner.open), gate = check, open = inner.open)

    findings = _check_before_review(loop, check)
    if findings != "":
        return _sent_back(_with_violations(findings, inner.open), gate = check, refused = findings)

    if loop.lane_check != None and not loop.lane_check_first:
        findings = loop.lane_check(inner.lane)
        if findings != "":
            return _sent_back(_with_violations(findings, inner.open), gate = check, judged = judged)

    for entry in loop.checks:
        findings = entry(check)
        if findings != "":
            return _sent_back(_with_violations(findings, inner.open), gate = check)

    return _check_review(loop, check, inner, outer)

def _decision_problem(decision):
    """What is wrong with the output decision of the design step, or an empty text."""
    if decision not in DECISIONS:
        return "REFUSE: the design step wrote the decision %s. Use one of: %s." % (_shown(decision), ", ".join(DECISIONS))
    return ""

def _design_round(loop, pending, fixes, decided, outer, lane):
    """Runs the design step when the mechanism of the findings had design_after fixes, or when the review blames a dependency. Returns the end of the loop for a replace or a delete, or the findings for the fix."""
    mechanism = pending.mechanism
    if mechanism == "" or (pending.blamed == "" and fixes.get(mechanism, 0) < loop.design_after) or mechanism in decided:
        return pending

    if stopped_before(loop.item, "before-design-%d" % outer, lane.head_sha, loop.guard) != None:
        return struct(end = _ended(loop, lane.head_sha, stopped = True, gate = pending.gate, review = pending.review))

    design = agent(
        name = "design",
        label = "design",
        prompt = loop.design_prompt,
        model = loop.steps["design"]["model"],
        runner = loop.steps["design"]["runner"],
        fallback = loop.steps["design"]["fallback"],
        outputs = ["decision", "reason"],
        output_tries = 2,
        output_check = lambda design: _decision_problem(design.decision),
        edits = False,
        at = "",
        inputs = {"item": loop.item, "mechanism": mechanism, "fixes": fixes.get(mechanism, 0), "dependency": pending.blamed, "findings": pending.findings, "facts": loop.facts},
        idle_timeout = loop.idle_timeout,
    )
    capped(design, "design", loop.item)

    if design.violations != "":
        fail("REFUSE: the design step changed the item folder, and it is read-only. %s Check the folder. %s" % (design.violations, restart_steps(loop.item)))

    if design.decision != "keep":
        return struct(end = _ended(loop, lane.head_sha, gate = pending.gate, review = pending.review, design =struct(mechanism = mechanism, decision = design.decision, reason = design.reason)))

    decided[mechanism] = True
    return _sent_back("Design decision for %s: keep and patch. %s\n\n%s" % (mechanism, design.reason, pending.findings), mechanism, pending.gate, pending.review, open = pending.open)

# The fields that every agent result has. internal/workflow/results.go lists them in resultFields; the outputs that a call declares come in addition.
AGENT_FIELDS = ["text", "session", "transcript", "head_sha", "stop", "cost_usd", "cost_estimated", "cost_unknown", "input_tokens", "cached_input_tokens", "output_tokens", "reasoning_tokens", "rewrote", "committed", "skills", "commit_subject", "commit_body", "uncommitted"]

def _with_held_violations(fix, held, outputs):
    """The fix with the violations of the fixes that asked before it put in front of its own. It copies the fields of an agent result and the outputs that the call declared."""
    violations = "\n".join([text for text in held + [fix.violations] if text])
    fields = {name: getattr(fix, name) for name in AGENT_FIELDS + outputs}

    return struct(violations = violations, **fields)

# The first answer to a fix with no commit, after a red gate and after a review.
GATE_AGAIN = "run the gate again"
REVIEW_AGAIN = "review the commit again"

def _red_at(check, head):
    """True when the gate failed a step at the head. A gate with no verdict is not red."""
    return check != None and check.head == head and not check.passed and not is_void(check)

def _unanswered(loop, pending, fix, reviewed):
    """True when a review sent the findings, and the fix left them open with no word: it claims no id as resolved and declares none wontfix.
    A claim goes to the next review, which judges it. So do a fix that broke a rule and a commit after reviewed, the head of the last review. A head that only the check of the lane sent back needs no commit."""
    if fix.head_sha != reviewed or fix.violations != "" or (pending.review == None and pending.open == ""):
        return False

    claims = json.decode(fix.resolved) + json.decode(fix.wontfix)
    return claims == [] and any([entry["state"] == "open" for entry in loop.book["entries"]])

def _ask_about(loop, pending, fix, reviewed):
    """Holds the item when the fix made no commit and the next check would judge the same commit for the same reason. Returns the answer of hold_unmoved with again, the choice of the owner, or None when there is no question.
    The answer GATE_AGAIN holds until that gate runs: a head that the check of the lane sent back before it gets no second question."""
    again = GATE_AGAIN if _red_at(pending.gate, fix.head_sha) else REVIEW_AGAIN
    if _uncommitted(fix) != "" or (again == REVIEW_AGAIN and not _unanswered(loop, pending, fix, reviewed)):
        return None

    if again == GATE_AGAIN and loop.last["again"] == fix.head_sha:
        return struct(stop = False, text = "", again = again)

    asked = hold_unmoved("unmoved-fix-%d" % loop.calls["unmoved"], loop.item.id, fix, pending.gate, again)
    if again == GATE_AGAIN and asked.text == "" and not asked.stop:
        loop.last["again"] = fix.head_sha
    return struct(stop = asked.stop, text = asked.text, again = again if asked.text == "" else "")

def _scoped_fix(loop, pending, fixes, decided, outer, inner, lane, reviewed):
    """Runs the design round when it is due, then one scoped fix of the findings. Returns the end of the loop, or the fix lane.
    A fix that made no commit is not pushed. When the same commit would get the same check again, the item goes on hold: again holds the answer GATE_AGAIN or REVIEW_AGAIN, and an answer for the agent starts another fix, up to HOLD_ASKS times."""
    pending = _design_round(loop, pending, fixes, decided, outer, lane)
    if pending.end != None:
        return pending

    held_violations = []
    for asks in range(HOLD_ASKS + 1):
        done = _one_fix(loop, pending, outer, inner, lane)
        if done.end != None:
            return done

        fix = done.lane
        if held_violations:
            fix = _with_held_violations(fix, held_violations, loop.fix_outputs + LEDGER_FIX_OUTPUTS)
            loop.lanes[-1] = fix

        goes_on = fix.head_sha != lane.head_sha
        if not goes_on:
            # An open run that pushed the same head after this fix goes on as it was recorded. The name holds the commit, so it is new for each question of a run.
            loop.calls["unmoved"] += 1
            goes_on = not patched("unmoved-fix-%d-%s" % (loop.calls["unmoved"], fix.head_sha[:12]))

        asked = None if goes_on else _ask_about(loop, pending, fix, reviewed)
        if asked == None or (asked.again != "" and not asked.stop):
            break

        if asked.stop:
            item_stop(name = "unmoved-stop", step = "fix", code = HELD[1], reason = "The fix agent made no commit, and the owner stopped the run. %s" % restart_steps(loop.item))
            return struct(end = _ended(loop, fix.head_sha, stopped = True, gate = pending.gate, review = pending.review))

        if asks == HOLD_ASKS:
            fail("REFUSE: the fix agent made no commit, also after %d answers. Check the item. %s" % (HOLD_ASKS, restart_steps(loop.item)))

        # The answer goes to the agent that asked. Its head is the head of the lane before it, and its session is a fresh one after a hand-off.
        lane = fix
        held_violations = [fix.violations]
        pending = _sent_back(_with_violations(pending.findings, asked.text), pending.mechanism, pending.gate, pending.review, blamed = pending.blamed, judged = pending.judged, open = pending.open)

    # The engine pushes the head of the fix. The lease is the head of the lane before it, which the caller or the last fix pushed.
    if loop.push_branch != "" and goes_on:
        push(name = "push-fix-%d" % inner, branch = loop.push_branch, head = fix.head_sha, expect = lane.head_sha)

    if pending.mechanism != "":
        fixes[pending.mechanism] = fixes.get(pending.mechanism, 0) + 1

    return struct(end = None, lane = fix, again = asked.again if asked != None else "")

def _one_fix(loop, pending, outer, inner, lane):
    """Runs one fix agent, with each question that it asks, and records its claims in the ledger. Returns the end of the loop, or the fix lane."""
    if stopped_before(loop.item, "before-fix-%d" % outer, lane.head_sha, loop.guard) != None:
        return struct(end = _ended(loop, lane.head_sha, stopped = True, gate = pending.gate, review = pending.review))

    # The fixes after candidate k are fix round k, and the fixes inside candidate 1 are round 1. The rounds up to escalate_after run on the step fix, and they go on in the session of the last lane
    # when fix and implement name the same runner: a session belongs to one login. A fix that was handed off ended in a fresh session, so the full session before it is not resumed again.
    # Later rounds start a fresh agent on the step fix_late, or on fix when the project names no fix_late.
    round = max(outer - 1, 1)
    early = round <= loop.escalate_after
    goes_on = early and loop.impl.session != "" and loop.steps["fix"]["runner"] == loop.steps["implement"]["runner"]
    chosen = loop.steps["fix"] if early else loop.steps.get("fix_late", loop.steps["fix"])
    fix = (loop.fix_agent or agent)(
        name = "fix-scoped-%d" % inner,
        label = _labelled(loop, "fix", loop.fix_cap),
        prompt = loop.fix_prompt,
        model = chosen["model"],
        runner = chosen["runner"],
        fallback = chosen["fallback"],
        resume = lane.session if goes_on else "",
        outputs = loop.fix_outputs + LEDGER_FIX_OUTPUTS,
        output_tries = 2,
        output_check = lambda fix: _fix_check(loop, fix),
        inputs = {"item": loop.item, "round": round, "findings": pending.findings, "facts": loop.facts},
        data = _data_of(loop, True),
        idle_timeout = loop.idle_timeout,
        **loop.scope
    )
    capped(fix, "fix", loop.item)
    kept_history(fix, "fix", loop.item)
    loop.lanes.append(fix)

    # A fix that wrote a note for the owner is answered by lane_answers, which holds the item, waits and resumes the fix with the answer. The resumed fix may ask again, up to HOLD_ASKS times.
    # With no lane_answers, a note ends the loop: the caller holds the item with the note, and no agent starts after it.
    # The resumed fix replaces the fix that asked, and the reviews read the violations of the lane. The violations of each fix that asked go to the resumed fix.
    asks = 0
    held_violations = []
    for _ in range(HOLD_ASKS + 1):
        asked = loop.lane_asks(fix) if loop.lane_asks != None else ""
        if asked == "":
            break

        if loop.lane_answers == None:
            return struct(end = _ended(loop, fix.head_sha, asked = asked, gate = pending.gate, review = pending.review))

        if asks == HOLD_ASKS:
            fail("REFUSE: the fix lane held the item %d times in one fix, and each hold got an answer. Check the item. %s" % (HOLD_ASKS, restart_steps(loop.item)))

        asks += 1
        held_violations.append(fix.violations)
        loop.calls["answer"] += 1
        resume = dict(loop.scope, idle_timeout = loop.idle_timeout, model = chosen["model"], runner = chosen["runner"], outputs = loop.fix_outputs + LEDGER_FIX_OUTPUTS, output_tries = 2, output_check = lambda fix: _fix_check(loop, fix), label = "fix %d/%d" % (loop.calls["fix"], loop.fix_cap))
        fix = loop.lane_answers(fix, asked, loop.calls["answer"], resume)
        capped(fix, "fix", loop.item)
        kept_history(fix, "fix", loop.item)
        loop.lanes[-1] = fix

    if asks > 0:
        fix = _with_held_violations(fix, held_violations, loop.fix_outputs + LEDGER_FIX_OUTPUTS)
        loop.lanes[-1] = fix

    _absorb_fix(loop, fix)

    return struct(end = None, lane = fix)

def _fix_until_candidate(loop, pending, fixes, decided, outer, lane, before):
    """The scoped loop: a fix of the open findings, then a scoped review of the head, up to MAX_INNER times. It runs no gate.
    A fix that leaves changes with no commit takes its turn with no review: the next fix gets the paths. The review after it judges the diff since the last review.
    A head that a scoped review approved and that only the check of the lane sent back gets no second scoped review when the fix made no commit.
    When the owner lets the gate run again at the commit that it failed on, the head is the candidate at once, with the findings that were open before that gate.
    before is the head of the last review when no review read the fixes after it, and it is empty when there are none. The result holds it for the next candidate.
    Returns the end of the loop, or the lane whose head is the candidate. open holds the findings that the last turn left, and breach the read-only violations of its review."""
    breach = ""
    for inner in range(1, MAX_INNER + 1):
        # Only the first candidate after a clean implementer has no findings due. Its first review judges the diff of the implementer, as no fix ran.
        first = not pending.due
        again = ""
        before = before or lane.head_sha
        if pending.due:
            fixed = _scoped_fix(loop, pending, fixes, decided, outer, inner, lane, before)
            if fixed.end != None:
                return fixed
            lane = fixed.lane
            again = fixed.again

        if again == GATE_AGAIN:
            return struct(end = None, lane = lane, open = pending.open, breach = "", before = "")

        if _uncommitted(lane) != "":
            # The report of a gate that failed at this head stays behind the paths: no gate runs again before the owner asks for it.
            findings = _with_violations(pending.gate.report, _left_files(lane)) if _red_at(pending.gate, lane.head_sha) else _left_files(lane)
            pending = _sent_back(findings, gate = pending.gate, review = pending.review, open = pending.open)
            continue

        if pending.judged and lane.head_sha == before and lane.violations == "":
            return struct(end = None, lane = lane, open = "", breach = "", before = "")

        if stopped_before(loop.item, "before-scoped-review-%d" % outer, lane.head_sha, loop.guard) != None:
            return struct(end = _ended(loop, lane.head_sha, stopped = True, gate = pending.gate, review = pending.review))

        name = FIRST_REVIEW if first else "scoped-review-%d" % inner
        scope = "the diff of the implementer" if first else "the diff of the last fix"
        since = "origin/" + loop.base if first else before

        # The diff since the last review is empty here, and a review of nothing would close every finding. So the owner gets a review of the whole change.
        if again == REVIEW_AGAIN:
            scope, since = "the whole pull request", "origin/" + loop.base
        review = agent(name = name, **_review_args(loop, lane.head_sha, lane.violations, scope, [], since))
        capped(review, "review", loop.item)
        _absorb_review(loop, review)
        if review.verdict == "reject":
            return struct(end = _ended(loop, lane.head_sha, rejected = True, gate = pending.gate, review = review))

        if _verdict_of(loop, review) == "approve" and lane.violations == "" and review.violations == "":
            return struct(end = None, lane = lane, open = "", breach = "", before = "")

        pending = _sent_back_by(loop, review, _with_violations(review.text, review.violations, lane.violations), pending.gate)
        before = ""
        breach = review.violations

    # The last scoped review asked for changes, or the last fix left changes with no commit. The findings go to the full checks, and the violations of the review keep the full review from a clean approve.
    return struct(end = None, lane = lane, open = pending.findings, breach = breach, before = before)

def review_fix(item, impl, review_prompt, fix_prompt, base, steps, rounds = 6, follow_ups = "allow", design_prompt = "", guard = {}, allow = None, review_outputs = [], fix_outputs = [], lane_check = None, lane_check_first = False, gate_when_ready = False, lane_asks = None, lane_answers = None, fix_agent = None, facts = {}, data = None, review_check = None, checks = [], design_after = DESIGN_AFTER, void_reruns = VOID_RERUNS, void_asks = VOID_ASKS, escalate_after = FIX_ESCALATE_AFTER, push_branch = "", idle_timeout = "", review_problem = None):
    """Runs the loop and returns a struct with head, stopped, exhausted, rejected, design, held, uncommitted, refused, gate, review, verdict, host_losses, host_lost, lanes and ledger. docs/design/durable-loop.md describes the loop.
    A lane that leaves changes with no commit goes back to a fix with the paths before any review or gate. uncommitted lists the paths that are still there when the rounds end.
    refused is the text of the checks before review when they refused the last candidate of an exhausted loop.

    steps is a dict from a step name to {"model": text, "runner": text}. The entries implement, review and fix are required, design is required with a design_prompt, and fix_late is optional.
    The library holds no model. An empty runner means the pool pick. design_after, void_reruns, void_asks and escalate_after are the limits of the loop, and the constants of the same names are their defaults.
    base is the base branch of the item. The gate of each candidate runs on it, and the checks before review compare the head with origin/<base>. The loop fetches that branch once, before its first step.
    rounds caps the candidates. With 0 the loop runs no agent and ends exhausted at the head of the implementer. checks lists functions of one argument, the passed gate, that run after the checks before review and before the full review.
    Each returns an empty text for a clean head, or the findings as text, which send the candidate back to a fix.
    review_check is a function of one argument, the full review, that runs after each full review whose verdict is not reject. A reason ends the loop: held holds it.
    guard holds the settings of the checks before every agent of the loop: base and stacked_on (the branch of the open parent of a stacked pull request, which the pull request may target too) for preflight, and hold, own and own_draft (the number of the draft that the run opened, which is no stop) for claim_stop. A stop ends the loop with stopped set.
    allow lists the globs that a fix may change, and None is no scope. A list that before_review refuses stops the item before the first step of the loop.
    design_prompt turns on the design round: each review then writes the outputs `mechanism` and `dependency`. A review that names a dependency sends its findings to the design step before the next fix, whatever the fixes on the mechanism. review_outputs lists more outputs of the full review, and fix_outputs lists more outputs of each fix.
    lane_check is a function of one argument, the lane (the result of the implement or fix agent) that made the candidate head. It runs after the checks before review and before checks.
    With lane_check_first = True it runs before the gate, so a finding of it costs no gate, and a head that passed its gate keeps the result for the next candidate. A workflow with open runs passes patched("<name>") there, and a run that is past that call keeps its order.

    It returns an empty text for a clean lane, or the findings as text, which send the candidate back to a fix. lanes in the result lists the fix agents of the loop, so the caller can read their outputs.
    gate_when_ready = True keeps work that cannot be the last out of the loop, and a workflow with open runs passes patched("<name>") there too. It turns on three rules.
    A candidate whose last scoped review left a finding with the severity blocking open gets no check and no gate: it goes back to a fix, and it uses up one of the rounds.
    A finding with the severity pre-existing gets the state older in the ledger. It does not count for the verdict, no fix gets it, and the caller reads it from ledger in the result and files it. The review prompt reads the input older_apart, which is true then.
    A head that a scoped review approved and that only lane_check sent back gets no second scoped review when the fix made no commit. It still gets its gate and its full review.
    lane_asks is a function of one argument, each fix agent right after it ran. It returns the note for the owner that the fix wrote, or an empty text. It calls no builtin but struct, as the output_check of a fix calls it too. A note ends the loop with asked set, before the ledger and the push of that fix, unless lane_answers is set.
    lane_answers is a function of four arguments: the fix agent that asked, its note, the number of the answer in the run (from 1, for unique step names) and a dict of the keywords that resume the fix agent (model, runner, outputs, output_tries, output_check, label, idle_timeout and the allow_paths scope).
    It holds the item, waits for an answer and returns the fix agent that it resumed with it. That result replaces the fix, and lane_asks reads it again: a note asks again, up to HOLD_ASKS times in one fix, and then the loop refuses. The violations of each fix that asked go in front of the violations of the resumed fix.
    fix_agent is a function that starts each fix agent in place of the agent builtin, and takes the same keywords. None starts each fix with agent. A project hands a fix off at its context cap with it.
    push_branch is the branch that the caller pushed the head of impl to. Each fix then pushes its head there, with the head before the fix as the lease. Empty pushes nothing.
    facts is the value of the facts() builtin, passed to each agent.
    data is the data keyword of each review and each fix: a dict that the engine writes to the data file that the prompt names. None gives no data file.
    idle_timeout is the idle_timeout of each agent of the loop, a duration text. An empty text sets no limit.
    review_problem is a function of two arguments, a review that has the form of its findings and whether it is the first answer of that review. It runs for each scoped review and full review.
    It returns an empty text, or what is wrong, which gives the review its second try. It must return an empty text for a wrong second answer that the caller does not want to stop the run. None checks nothing more.
    follow_ups is "allow" or "forbid". With "forbid", each review writes the output `open`, one text with a line for each open finding and an empty text for none,
    and a review with an open finding has the verdict changes unless its verdict is reject. The result field verdict holds the verdict of the last full review with that rule applied.
    Each review writes the output findings, a JSON list of objects with the text keys id, severity, path and text, and an empty id for a new finding.
    Each fix writes the outputs resolved, a JSON list of ids, and wontfix, a JSON list of objects with the keys id and reason. The loop keeps the findings in a ledger of this run and mints the id f-<n> of a new finding.
    Each review, fix and design step has two tries, and an output with a wrong form is corrected in the second one.
    The data file of a review holds every entry under the key ledger, and the data file of a fix holds the open entries. The result field ledger lists the entries.
    """
    if follow_ups not in ["allow", "forbid"]:
        fail("REFUSE: review_fix got follow_ups %r. Use \"allow\" or \"forbid\"." % (follow_ups,))

    if data != None and "ledger" in data:
        fail("REFUSE: the data of review_fix has the key ledger, which the ledger writes. Rename the key.")

    for name in review_outputs:
        if name == LEDGER_REVIEW_OUTPUT:
            fail("REFUSE: review_outputs lists the output %s, which the ledger writes. Remove it from review_outputs." % name)

    for name in fix_outputs:
        if name in LEDGER_FIX_OUTPUTS:
            fail("REFUSE: fix_outputs lists the output %s, which the ledger writes. Remove it from fix_outputs." % name)

    _checked_allow(allow)
    kept_history(impl, "implement", item)

    if rounds > 0:
        base_fetch(base = base, name = "loop-base")

    loop = struct(
        item = item,
        impl = impl,
        base = base,
        review_prompt = review_prompt,
        fix_prompt = fix_prompt,
        follow_ups = follow_ups,
        scope = {"allow_paths": allow} if allow != None else {},
        allow = allow,
        design_prompt = design_prompt,
        steps = _checked_steps(steps, design_prompt),
        design_after = design_after,
        void_reruns = void_reruns,
        void_asks = void_asks,
        escalate_after = escalate_after,
        guard = guard,
        review_problem = review_problem,
        review_outputs = review_outputs,
        fix_outputs = fix_outputs,
        lane_check = lane_check,
        lane_check_first = lane_check_first,
        gate_when_ready = gate_when_ready,
        lane_asks = lane_asks,
        lane_answers = lane_answers,
        fix_agent = fix_agent,
        lanes = [],
        facts = facts,
        data = data,
        idle_timeout = idle_timeout,
        review_check = review_check,
        checks = checks,
        push_branch = push_branch,
        host = {"losses": 0, "lost": False},
        last = {"gate": None, "again": ""},
        calls = {"fix": 0, "review": 0, "answer": 0, "unmoved": 0},
        book = {"entries": [], "count": 0},
        review_cap = rounds * (MAX_INNER + 1),
        fix_cap = rounds * MAX_INNER,
    )
    lane = impl
    left = _left_files(impl) if _uncommitted(impl) != "" else impl.violations
    pending = _sent_back(left, due = left != "")
    fixes = {}
    decided = {}
    before = ""

    for outer in range(1, rounds + 1):
        inner = _fix_until_candidate(loop, pending, fixes, decided, outer, lane, before)
        if inner.end != None:
            return inner.end

        lane = inner.lane
        before = inner.before
        pending = _check_candidate(loop, inner, outer)
        if pending.end != None:
            return pending.end

    return _ended(loop, lane.head_sha, exhausted = True, gate = pending.gate, review = pending.review, uncommitted = _uncommitted(lane), refused = pending.refused)
