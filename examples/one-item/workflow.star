# One GitHub issue becomes one draft pull request that passed the review loop of the library. Nothing is merged: the owner merges.
# Run an item with `beehest run <item> <project> --workflow workflow.star`.

load("@beehest//claims.star", "branch_stop")
load("@beehest//review_fix.star", "capped", "kept_history", "review_fix", "restart_steps")

# The model of each step. implement also does the plan and the sweep, and design is the step that review_fix runs when a fix of one file keeps failing.
STEPS = {
    "implement": {"model": "sonnet"},
    "review": {"model": "opus"},
    "fix": {"model": "sonnet"},
    "design": {"model": "opus"},
}

# The most candidates of the review loop. Each one goes through the gate, the checks and a full review.
ROUNDS = 3

# The forms of the keys that no file may hold: an AWS access key id, a private key and a GitHub token.
SECRETS = ["AKIA[0-9A-Z]{16}", "-----BEGIN [A-Z ]*PRIVATE KEY-----", "gh[pousr]_[A-Za-z0-9]{36}"]

def secrets(check):
    """A check of this project: no file of the head holds a key. The finding names the files and never the key, which the run would record.
    The branch is on the remote before this check runs, so a key that it finds must also be revoked."""
    patterns = []
    for pattern in SECRETS:
        patterns += ["-e", pattern]
    found = command(name = "secrets", run = ["git", "grep", "-I", "-l", "-E"] + patterns + [check.head], at = "")
    # git grep ends with code 1 when no file matches, and with a higher code when it cannot read.
    if found.rc > 1:
        fail("REFUSE: git grep could not read the head %s: %s" % (check.head, found.stderr.strip()))
    if found.stdout == "":
        return ""
    return "These files hold a key. Remove each key. The history of the branch can still hold it, so the owner must also revoke it:\n" + found.stdout

def main(item):
    # The push fails when the branch of the item holds commits that this run does not start with, so such an item stops before the first agent.
    if not branch_stop(name = "start", pulls = True).ok:
        return

    base = facts().base_branch
    implement_model = STEPS["implement"]["model"]

    plan = agent(name = "plan", prompt = "prompts/plan.md", model = implement_model, edits = False, inputs = {"item": item})
    capped(plan, "plan", item)

    implement = agent(name = "implement", prompt = "prompts/implement.md", model = implement_model, inputs = {"item": item, "plan": plan.text})
    capped(implement, "implement", item)
    kept_history(implement, "implement", item)

    # The sweep goes on in the session of the implement step: it reads its own diff and repairs what it finds, before anybody else reads it.
    sweep = agent(name = "sweep", prompt = "prompts/sweep.md", model = implement_model, resume = implement.session, inputs = {"item": item, "base": base})
    capped(sweep, "sweep", item)
    # A run that starts on the commits of an earlier run can add none, so the question is what the branch holds, not what this run committed.
    ahead = command(name = "ahead", run = ["git", "rev-list", "--count", "origin/%s..%s" % (base, sweep.head_sha)], at = "")
    if ahead.rc != 0 or ahead.stdout.strip() == "0":
        fail("REFUSE: the branch of item %s has no commit to review beyond %s (git rev-list ended with code %d). %s" % (item.id, base, ahead.rc, restart_steps(item)))

    push(name = "push", branch = item.id, head = sweep.head_sha, expect = "")
    draft = pr_open(name = "draft", title = item.title, body = item.body, base = base)

    # The loop pushes each fix to the branch of the draft.
    loop = review_fix(item, sweep, "prompts/review.md", "prompts/fix.md", base = base, steps = STEPS, rounds = ROUNDS, design_prompt = "prompts/design.md", checks = [secrets], push_branch = item.id)

    # The stop for the owner. The loop ends with no approval at the round limit, at a reject, or when its design step wants another design.
    if loop.exhausted or loop.design != None or loop.verdict != "approve":
        reason = "the round limit of %d" % ROUNDS if loop.exhausted else "its design step: %s" % loop.design.reason if loop.design != None else "the review"
        open = "\n".join(["- %s: %s" % (f["path"], f["text"]) for f in loop.ledger if f["state"] == "open"]) or "No finding of a review: the gate or a check refused the last candidate."
        fail("REFUSE: pull request #%d of item %s stays a draft. The review loop stopped with no approval at %s. The open findings:\n%s\n%s" % (draft.number, item.id, reason, open, restart_steps(item)))

    pr_comment(name = "owner", key = "owner", text = "The gate, the checks and the review accepted commit %s. Review and merge this pull request." % loop.head)
