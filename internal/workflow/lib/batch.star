# The batch of a round: fold the members onto the base tip with git, gate the union once, split a red union by halves, and land a green union with one merge call.
# A member is rejected only on a red that two gate runs measured on its tree, and land = False gates and splits the union without landing it.
# batch_merge returns the result of the batch, and issue_audit is the read of the issues after it.
# A project that wants another policy copies this file into its workflow folder and loads it with load("//batch.star", "batch_merge").

# The reasons that a member is rejected or deferred.
REASON_CONFLICT = "conflict"
REASON_RED = "red"
REASON_RED_ON_TOP = "red on top of the merged members"
REASON_MOVED = "the base moved while the batch ran; run the batch again"

# The note of a batch that landed nothing, so no issue was read.
NO_LANDING_NOTE = "issue states: no member landed, so no read ran."

# The note of a batch whose project tracker has no issue numbers, so the issue states were not checked.
NO_ISSUE_NUMBERS_NOTE = "issue states: the tracker of the project has no issue numbers, so no read ran."

# The number of lost gate jobs with a proof that end a call: the first loss gates the union again, and the second ends the call.
LOST_JOBS_OF_A_CALL = 2

# The author and committer of the union commits. They exist in the object database of the worktree only, and no forge sees them.
IDENTITY = ["-c", "user.name=beehest", "-c", "user.email=beehest@localhost"]

# git cat-file -e exits with 1 or 128 for an object that the repository does not hold, and git merge-tree exits with 1 for a conflict.
NO_OBJECT = [1, 128]
CONFLICT = 1

def _git(st, args, allowed):
    """Runs git in the worktree of the item and returns its result. An exit code that is not 0 and not in allowed ends the call with the output of git."""
    out = command(name = st["name"] + ".git", run = ["git"] + IDENTITY + args, at = "")
    if out.rc != 0 and out.rc not in allowed:
        fail("batch %s: git %s failed with exit code %d: %s" % (st["name"], args[0], out.rc, out.stderr.strip()))
    return out

def _merge_tree(st, ours, theirs):
    """Merges theirs into ours without a working copy: the tree of the merge, and whether it conflicts."""
    out = _git(st, ["merge-tree", "--write-tree", ours, theirs], [CONFLICT])
    return struct(tree = out.stdout.split("\n")[0].strip(), conflict = out.rc == CONFLICT)

def _members(name, prs):
    """The members in item order. Each needs an item and a head, and no item is listed twice."""
    if name == "":
        fail("batch_merge needs a `name` that is not empty. The name makes the step names of the call unique")
    members = sorted(prs, key = lambda m: m.item)
    for i, m in enumerate(members):
        if m.item == "" or m.head == "":
            fail("batch %s: a batch member needs an item and a head commit" % name)
        if i > 0 and members[i - 1].item == m.item:
            fail("batch %s: the batch lists %s twice" % (name, m.item))
    return members

def _reject(st, item, reason):
    st["decided"][item] = True
    st["rejected"].append(struct(item = item, reason = reason))

def _stop(st, reason):
    """Ends the batch. The members not decided so far are deferred with the reason."""
    st["stopped"] = True
    st["stop_reason"] = reason

def _present(st, members):
    """Rejects each member whose head is not in the repository, and returns the others."""
    present = []
    for m in members:
        if _git(st, ["cat-file", "-e", m.head + "^{commit}"], NO_OBJECT).rc != 0:
            _reject(st, m.item, "head %s of %s is not in the repository; fetch it" % (m.head, m.item))
        else:
            present.append(m)
    return present

def _culprit(st, included, m):
    """The first earlier member that conflicts with m by itself. When only the fold of several conflicts, the last earlier member.
    A member that conflicts with the fold and not with the tip alone has an earlier member."""
    for earlier in included:
        if _merge_tree(st, earlier.head, m.head).conflict:
            return earlier.item
    return included[-1].item

def _union(st, members):
    """Folds the members in order onto the base tip. A member that conflicts with the tip alone is a conflict, and one that conflicts only with an earlier member is held."""
    tip = st["tip"]
    commit, tree = tip.commit, tip.tree
    included, held, conflicts = [], [], []
    for m in members:
        made = _merge_tree(st, commit, m.head)
        if not made.conflict:
            commit = _git(st, ["commit-tree", made.tree, "-m", "beehest batch union", "-p", commit, "-p", m.head], []).stdout.strip()
            tree = made.tree
            included.append(m)
        elif _merge_tree(st, tip.commit, m.head).conflict:
            conflicts.append(m)
        else:
            held.append(struct(member = m, blame = _culprit(st, included, m)))
    return struct(commit = commit, tree = tree, included = included, held = held, conflicts = conflicts)

def _sort(st, u):
    """Routes the members that a union left out. In the first round a conflict with the base is rejected and a conflict with an earlier member is held for the retry.
    In the retry no member is held again, and a conflict names the earlier member that landed, or the base."""
    for m in u.conflicts:
        reason = REASON_CONFLICT
        if st["retry"]:
            blame = st["with"].get(m.item, "")
            reason = "conflicts with " + (blame if blame in st["merged"] else "base")
        _reject(st, m.item, reason)
    for h in u.held:
        if st["retry"]:
            _reject(st, h.member.item, "conflicts with " + h.blame)
        else:
            st["with"][h.member.item] = h.blame
            st["held"].append(h.member)

def _void(g):
    """The reason of a gate that gave no result about the code: no step failed and a step is unknown. Empty for a gate with a result."""
    statuses = [s["status"] for s in g.steps]
    if "fail" in statuses or "unknown" not in statuses:
        return ""
    return g.report.strip() or "a step of the gate is unknown"

def _gate_once(st, u):
    """Checks the union out in the worktree of the item and gates it. A lost job with a proof gates the same union again, and the second loss of the call is a void gate."""
    for _ in range(LOST_JOBS_OF_A_CALL):
        _git(st, ["checkout", "-q", "--detach", u.commit], [])
        if st["gate_run"]:
            g = gate(name = st["name"] + ".gate", run = st["gate_run"], at = "")
        else:
            g = gate(name = st["name"] + ".gate", pin_base = st["base"], at = "")
        if not g.host_loss:
            return struct(gate = g, void = _void(g))
        st["losses"].append(g.host_loss)
        st["host_losses"] = g.host_losses
        if len(st["losses"]) == LOST_JOBS_OF_A_CALL:
            first, second = st["losses"][0], st["losses"][1]
            return struct(gate = g, void = "the host lost two gate jobs of this batch: the gate job %s was lost on %s and the proof is %s; the gate job %s was lost on %s and the proof is %s" % (
                first["job"],
                first["host"],
                first["proof"],
                second["job"],
                second["host"],
                second["proof"],
            ))

def _run(st, u):
    """Gates a union once and returns its verdict. The gate must report the tree of the union, and a red union is remembered by its tree."""
    st["gates"] += 1
    ran = _gate_once(st, u)
    if ran.void != "":
        fail("the gate gave no result: %s. No member is blamed. Fix the cause and run the batch again" % ran.void.strip().rstrip("."))
    g = ran.gate
    if g.tree != u.tree:
        fail("batch %s: the gate ran on tree %s, and the union is tree %s" % (st["name"], g.tree, u.tree))
    passed = g.passed and len(g.steps) > 0 and [s for s in g.steps if s["status"] != "pass"] == []
    if not passed:
        st["red"][u.tree] = g
    return struct(passed = passed, gate = g)

def _verdict(st, u):
    """Gates a union, unless a union with the same tree was red before: then the verdict carries the gate of that union."""
    if u.tree in st["red"]:
        return struct(passed = False, gate = st["red"][u.tree])
    return _run(st, u)

def _keep(st, u):
    """Takes the members of a green union as green with no merge call: the union commit is the tip of the sets that follow."""
    st["tip"] = struct(commit = u.commit, tree = u.tree)
    for m in u.included:
        st["merged"].append(m.item)
        st["decided"][m.item] = True
    return []

def _land_union(st, u, g):
    """Merges the members of a green union in one merge call. A refused member is rejected and the members after it come back to be gated again.
    A base that moved, or a member that the forge cannot settle, stops the batch. With land = False it merges nothing and keeps the union as the tip."""
    if not st["land"]:
        return _keep(st, u)
    st["merges"] += 1
    out = _merge(st, u.included, g)
    st["tip"] = out.tip
    for item in out.merged:
        st["merged"].append(item)
        st["decided"][item] = True
    for r in out.rejected:
        _reject(st, r.item, r.reason)
    if out.moved:
        _stop(st, REASON_MOVED)
    elif len(out.deferred) > 0:
        _stop(st, out.deferred[0].reason)
    return [[m for m in u.included if m.item in out.rest]]

def _merge(st, members, g, red = None):
    """The one merge call of the library: the members, the gate of their union, and the base, the repository and the guards that batch_merge was given.
    With red, the red member that a gate judged alone, the call posts its failure and merges nothing."""
    return merge(
        name = "%s.red-%s" % (st["name"], red.item) if red else "%s.merge#%d" % (st["name"], st["merges"]),
        members = members,
        base = st["base"],
        repo = st["repo"],
        gate = g,
        hold = st["hold"],
        own = st["own"],
        forbid_text = st["forbid_text"],
    )

def _post_red(st, m, g):
    """Posts beehest/gate as a failure on the head of a member that a gate with a failed step judged alone. The merge call merges nothing for a red gate.
    A gate with no failed step judged no code red, so it posts nothing.
    A base that moved after the gate stops the batch with the moved reason, and the member stays undecided.
    With land = False the union commit that the gate ran on is not on the base, so the merge call cannot match it and no status is posted.
    Returns why the post was skipped, for example a project with no writer, or an empty text."""
    if not st["land"]:
        return ""
    if "fail" not in [s["status"] for s in g.steps]:
        return ""
    out = _merge(st, [m], g, red = m)
    if out.moved or len(out.rejected) == 0:
        _stop(st, REASON_MOVED)
        return ""
    note = out.rejected[0].reason
    red = "the gate failed on the union commit %s." % g.head
    return note[len(red):].strip() if note.startswith(red) else note

def _explain(st, g):
    """What the reason of a red member says after its first line: where it failed and what the owner can do. The output of the gate is in a code block,
    so the tracker reads no name and no issue number in it. A line that forbid_text matches is left out, because the step that posts the reason refuses it."""
    lines = g.failure.split("\n")
    kept = [line for line in lines if not forbidden_patterns(text = line, forbid_text = st["forbid_text"])]
    body = "\n".join(kept)
    fence = "```"
    for _ in range(len(body)):
        if fence not in body:
            break
        fence += "`"
    text = "The gate of the joined items failed, on this item together with the base and the members before it.\n\n%s\n%s\n%s\n" % (fence, body, fence)
    if len(kept) < len(lines):
        text += "Lines left out because they match a rule for public text: %d.\n" % (len(lines) - len(kept))
    return text + "\nFix the cause and run the item again. The run record holds the whole output."

def _confirm(st, u, first):
    """Gates the tree of the one member that the call would reject a second time, with no regard to the memo. A green confirm run lands the member and records the step that failed once.
    A red confirm run rejects it, and its gate is the one that posts the failure status. Returns the sets to land next and whether the member was rejected."""
    m = u.included[0]
    again = _run(st, u)
    if again.passed:
        failed = [s["name"] for s in first.gate.steps if s["status"] == "fail"]
        st["flaky"].append("member %s: the gate failed %s once on its tree and passed on the confirm run" % (m.item, "at " + ", ".join(failed) if failed else "with no failed step"))
        return struct(next = _land_union(st, u, again.gate), rejected = False)
    skipped = _post_red(st, m, again.gate)
    if st["stopped"]:
        return struct(next = [], rejected = False)
    reason = REASON_RED_ON_TOP if len(st["merged"]) > 0 else REASON_RED
    _reject(st, m.item, (reason + " " + skipped if skipped else reason) + "\n\n" + _explain(st, again.gate))
    return struct(next = [], rejected = True)

def _step(st, members):
    """Gates one set and lands it, or splits it in halves when the gate is red. A single red member is gated once more before it is rejected.
    Returns the sets to land next, in order, and whether a member was rejected."""
    u = _union(st, members)
    _sort(st, u)
    if len(u.included) == 0:
        return struct(next = [], rejected = False)
    seen = _verdict(st, u)
    if seen.passed:
        return struct(next = _land_union(st, u, seen.gate), rejected = False)
    if len(u.included) == 1:
        return _confirm(st, u, seen)
    half = (len(u.included) + 1) // 2
    return struct(next = [u.included[:half], u.included[half:]], rejected = False)

def _land(st, members):
    """Lands the members with a work stack in place of the recursion of a split. After a rejection the sets that wait are joined into one set, so they are gated once.
    A split of n members takes at most 2n - 1 sets, and each refusal adds one."""
    stack = [members]
    for _ in range(4 * len(members) + 4):
        if len(stack) == 0 or st["stopped"]:
            return
        todo = stack.pop()
        if len(todo) == 0:
            continue
        step = _step(st, todo)
        stack.extend(reversed(step.next))
        if step.rejected:
            waiting = []
            for held in reversed(stack):
                waiting.extend(held)
            stack = [waiting]

_PATCH_CHARS = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-"

def issue_audit(landed, integration = 0, name = "", parts = []):
    """Reads the issue of each landed item and, when integration is not 0, the issues that the integration pull request closes.
    An issue of a landed item that is still open is a finding, and so is an issue that the integration pull request closes, that no landed item names and that is not closed: an earlier landing of the round closed its own.
    `parts` lists the landed items that fixed only a part of their issue. Such an issue stays open, and a pull request that closes it is a finding.
    Give each call of a run its own `name`.
    A read that fails, of an issue or of the closing references, is a finding, never a pass, and the audit goes on. The id of an item of the GitHub tracker is the number of its issue.
    A tracker with no issue numbers gives no findings and the note NO_ISSUE_NUMBERS_NOTE: the first issue read tells it, or facts() when no id is a plain number.
    Returns struct(findings, note)."""
    plain = [item for item in landed if _plain_number(item)]
    if len(plain) == 0 and facts().tracker != "github":
        return struct(findings = [], note = NO_ISSUE_NUMBERS_NOTE)
    findings, claimed = [], {}
    for item in landed:
        if not _plain_number(item):
            findings.append("the id \"%s\" of a landed item is not a plain issue number, so its issue was not read" % item)
            continue
        if item in parts:
            continue
        number = int(item)
        claimed[number] = True
        read = issue_state(number = number, name = "%s.issue#%s" % (name, item))
        if read.error != "":
            findings.append("cannot read issue #%d: %s" % (number, read.error))
        elif not read.found:
            return struct(findings = [], note = NO_ISSUE_NUMBERS_NOTE)
        elif read.state != "CLOSED":
            findings.append("issue #%d of item %s is not closed after the batch landed (the forge says \"%s\")" % (number, item, read.state))
    if integration > 0:
        closing = pr_closing(pr = integration, name = name + ".closing")
        if closing.error != "":
            findings.append("cannot read the closing references of pull request #%d: %s" % (integration, closing.error))
        for number in sorted([int(ref[1:]) for ref in closing.issues if ref.startswith("#")]):
            if str(number) in parts:
                findings.append("pull request #%d closes issue #%d, and item %d fixed only a part of it" % (integration, number, number))
            elif number not in claimed and not (patched("audit-closed-refs-%s.%d" % (_patch_text("%s.%s" % (name, "-".join(landed))), number)) and _is_closed(number, "%s.ref#%d" % (name, number))):
                findings.append("pull request #%d closes issue #%d and no landed item names it" % (integration, number))
    return struct(findings = findings, note = "")

def _patch_text(text):
    """The text with each character that a patch name cannot hold, and each underscore, written as its number. Two texts give two results."""
    return "".join([c if c in _PATCH_CHARS else "_%d_" % ord(c) for c in text.codepoints()])

def _is_closed(number, name):
    """True when the forge says that issue `number` is closed. A read that fails says nothing, so the issue stays a finding."""
    read = issue_state(number = number, name = name)
    return read.error == "" and read.found and read.state == "CLOSED"

def _plain_number(item):
    """True for an id that is a plain issue number: digits only, with no leading zero."""
    return item != "" and item.lstrip("0123456789") == "" and not item.startswith("0")

def batch_merge(name, prs, base, repo, hold = "", own = {}, forbid_text = [], gate_run = [], integration = 0, land = True, parts = []):
    """Lands the pull requests of prs with one gate run for the whole set. The members fold in item order onto the base tip, the union is gated, and a red union splits in halves.
    A member that conflicts only with an earlier member is retried once on the new tip. gate_run replaces the project gate with a program.
    A single red member is rejected after a second gate run of its tree, and the sets that wait after it are gated together. A member whose second run is green lands, and flaky names the step that failed once.
    parts lists the items of prs that fix only a part of their issue, for issue_audit.
    With land = False nothing is merged and merged holds the members that the gate passed, for a round that hands the pull requests to the owner.
    Returns struct(merged, rejected, deferred, tip, tree, gates, findings, flaky, note, unproven, moved, host_loss, host_losses)."""
    members = _members(name, prs)
    st = {
        "name": name,
        "base": base,
        "repo": repo,
        "hold": hold,
        "own": own,
        "forbid_text": forbid_text,
        "gate_run": gate_run,
        "land": land,
        "flaky": [],
        "merged": [],
        "rejected": [],
        "decided": {},
        "with": {},
        "held": [],
        "red": {},
        "retry": False,
        "stopped": False,
        "stop_reason": "",
        "gates": 0,
        "merges": 0,
        "losses": [],
        "host_losses": 0,
    }
    # base_tip makes the worktree of the item, where every git command of the batch runs, so it comes first.
    # It also refuses a member whose code the run may not hold, so no git command folds that member and no gate builds it.
    start = base_tip(base = base, members = [m.item for m in members], name = name + ".tip")
    st["tip"] = struct(commit = start.commit, tree = start.tree)
    for refused in start.refused:
        _reject(st, refused.item, refused.reason)
    present = _present(st, [m for m in members if m.item not in st["decided"]])
    _land(st, present)
    if not st["stopped"] and len(st["held"]) > 0:
        st["retry"] = True
        _land(st, sorted(st["held"], key = lambda m: m.item))

    deferred = [struct(item = m.item, reason = st["stop_reason"]) for m in members if m.item not in st["decided"]]
    landed = [struct(item = m.item, head = m.head) for m in prs if m.item in st["merged"]]
    unproven = []
    findings, note = [], NO_LANDING_NOTE
    if st["land"] and len(landed) > 0:
        unproven = landing_proof(base = base, start = start, end = st["tip"], landed = landed, name = name + ".prove").unproven
        audit = issue_audit(landed = st["merged"], integration = integration, name = name, parts = parts)
        findings, note = audit.findings, audit.note

    return struct(
        merged = st["merged"],
        rejected = st["rejected"],
        deferred = deferred,
        tip = st["tip"].commit,
        tree = st["tip"].tree,
        gates = st["gates"],
        findings = findings,
        flaky = st["flaky"],
        note = note,
        unproven = unproven,
        moved = [],
        host_loss = st["losses"],
        host_losses = st["host_losses"],
    )
