# The checks that stop an item around an agent step: before it starts, and after it ends.

load("@beehest//claims.star", "claim_stop")

# The keys of a guard that claim_stop takes. The preflight call takes the others.
CLAIM_KEYS = ["hold", "own", "own_draft"]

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
