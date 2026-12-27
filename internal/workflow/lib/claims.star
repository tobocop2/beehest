# The claim stops of the remediation method: who else holds the item, whether a product decision holds it, and whether its pull request is a draft.
# The preflight builtin keeps the checks that protect a merge (state, branch, head and base). A caller runs it first, then claim_stop.

ASSIGNED = ("ASSIGNED", 11)
CLAIMED = ("CLAIMED", 10)
HELD = ("HELD", 9)
DRAFT = ("DRAFT", 8)
BRANCH = ("BRANCH", 13)

def _clear(number = 0):
    reason = "OK: the item has no pull request yet." if number == 0 else "OK: #%d is unchanged in every respect this checks." % number
    return struct(ok = True, stop = "UNCHANGED", code = 0, reason = reason)

def _is_own(login, logins):
    """An empty login is never own. Forge logins ignore case."""
    return login != "" and login.lower() in logins

def _foreign(assignees, logins):
    """The first assignee that is not own, or an empty text. An assignee with an empty login ends the search, and no one holds."""
    for login in assignees:
        if not _is_own(login, logins):
            return login
    return ""

def _stop(name, id, kind, lines):
    reason = "; ".join(lines)
    item_stop(name = name, step = "claim_stop:" + name, code = kind[1], reason = reason, id = id)
    return struct(ok = False, stop = kind[0], code = kind[1], reason = reason)

def _assigned(name, id, pull, logins):
    """The stop for an item or a linked issue that a login outside own holds, or None. The pull request comes first, then each link in the order of the body."""
    holder = _foreign(pull.assignees, logins)
    where = "#%d" % pull.number
    if holder == "":
        for n, link in enumerate(pull.links):
            text = link["repo"] + "#" + str(link["number"])
            holder = _foreign(issue_assignees(name = "%s-%d" % (name, n + 1), repo = link["repo"], number = link["number"]).assignees, logins)
            if holder != "":
                where = "the linked issue " + text
                break
    if holder == "":
        return None
    knows = "yes" if _is_own(holder, [who.lower() for who in [pull.author] + pull.reviewers if who != ""]) else "no"
    return _stop(name, id, ASSIGNED, [
        "STOP: %s is assigned to '%s', who is not on the list of own logins. The item is claimed. knows=%s" % (where, holder, knows),
        "  Recovery: leave the item to the holder and move to the next item. To take it, ask the holder first.",
    ])

def _quoted(text):
    """The text as one word of a POSIX shell."""
    return "'" + text.replace("'", "'\\''") + "'"

def _unheld(name, id, pull, branch):
    """The stop for a branch of the item on the remote with commits that the next run does not start with. It deletes nothing and names the commands that keep every commit."""
    item = id or branch.branch
    git = "git -C %s" % _quoted(branch.lane)
    ref = _quoted(branch.branch)
    lines = [
        "STOP: the branch '%s' on the remote holds commits that a new run of this item does not start with.%s" % (branch.branch, " #%d is open on it." % pull.number if pull.found else ""),
        "  If the branch is not yours, ask its author first.",
    ]
    goon = "%s worktree prune && %s fetch --no-recurse-submodules origin %s:%s && beehest run %s" % (git, git, ref, ref, _quoted(item))
    if branch.tree:
        kept = branch.tree + ".kept"
        goon = "mv %s %s && %s" % (_quoted(branch.tree), _quoted(kept), goon)
    lines.append("  To go on from those commits, run: %s" % goon)
    if branch.tree:
        lines.append("  A worktree has the branch checked out. That command moves it, with each file that is not committed, to %s." % kept)
    lines.append("  If git refuses that, both sides have commits: bring them together in a clone of your own.")
    if not pull.found:
        aside = _quoted("FETCH_HEAD:refs/heads/%s-kept-%s" % (branch.branch, branch.sha[:8]))
        lines.append("  To start again and keep those commits under another name, run: %s fetch --no-recurse-submodules origin %s && %s push --atomic %s origin %s %s && beehest run %s" % (git, ref, git, _quoted("--force-with-lease=refs/heads/%s:%s" % (branch.branch, branch.sha)), aside, _quoted(":refs/heads/" + branch.branch), _quoted(item)))
    return _stop(name, id, DRAFT if pull.found and pull.draft else BRANCH, lines)

def claim_stop(name, id = "", hold = "", own = {}, own_draft = 0):
    """Reads the pull request of the item and returns the first claim stop, or a clear result. The result has the fields of preflight: ok, stop, code and reason.

    id is the item, and an empty id is the item of the run. A pull request that is not open gives a clear result: the preflight call reports it.
    The order is assigned (the pull request, then each linked issue in the order of the body), claimed, held, branch, draft. The codes are 11, 10, 9, 13 and 8.
    With own logins and no own_draft, the call also reads the branch of the item on the remote. Commits on it that a new run does not start with stop the item, with code 8 under a draft and 13 else.
    A draft on a branch whose commits a new run starts with is no stop. A remote that cannot be read is no stop: the push at the end refuses such a branch.
    own is {"logins": [...]}. A pull request of another author, and an assignee of the pull request or of a linked issue who is not in the list, claim the item. An empty list checks neither.
    hold is the label that holds an item, and an empty hold holds nothing. own_draft is the number of the draft that the run opened itself, and that draft is no stop. Zero means that every draft stops.
    name makes the step names of the call unique. A stop of the item of the run shows as the step claim_stop:<name> in the result of the run.
    A read that fails, or a read with no draft flag or label list, ends the run with an error and never passes. With own logins set, so does a read with no assignee list or a body link that is not an int, unless an assignee of the pull request that is not own can be read: that assignee stops first.
    """
    if type(own) != "dict":
        fail("REFUSE: claim_stop got own %r. Pass a dict such as {\"logins\": [\"owner\"]}." % (own,))
    if type(own_draft) != "int" or own_draft < 0:
        fail("REFUSE: claim_stop got own_draft %r. Pass the number of the draft that the run opened, or 0 for none." % (own_draft,))

    pull = pr_read(name = name, id = id)
    if pull.found and pull.state != "OPEN":
        return _clear(pull.number)

    logins = [login.lower() for login in own.get("logins", []) if login != ""]
    if pull.found and logins:
        if pull.unread and _foreign(pull.assignees, logins) == "":
            fail("cannot read #%d: %s" % (pull.number, "; ".join(pull.unread)))
        stop = _assigned(name, id, pull, logins)
        if stop:
            return stop
        if not _is_own(pull.author, logins):
            return _stop(name, id, CLAIMED, [
                "STOP: #%d is open and its author is '%s', who is not on the list of own logins. The item is claimed." % (pull.number, pull.author or "null"),
                "  Recovery: leave the item to its author and move to the next item.",
            ])
    if hold != "" and hold in ",".join(pull.labels).split(","):
        return _stop(name, id, HELD, [
            "STOP: #%d now carries the '%s' label. A product decision is open; nothing merges." % (pull.number, hold),
            "  Recovery: write the judgement on the issue and move to the next item.",
        ])
    mine = False
    if logins and own_draft == 0:
        branch = remote_branch(name = name, id = id)
        if branch.found and not branch.held:
            return _unheld(name, id, pull, branch)
        mine = branch.held
    if pull.draft and pull.number != own_draft and not mine:
        return _stop(name, id, DRAFT, [
            "STOP: #%d is a DRAFT. It is not mergeable and may be mid-rework by its author." % pull.number,
            "  Recovery: review it if you were sent to review it, but do not merge and do not push",
            "  without saying so on the pull request first.",
        ])
    return _clear(pull.number)
