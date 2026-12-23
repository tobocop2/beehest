# A workflow for a project with no tracker and no forge: the items are in local.db, and the result is a branch in the source repository.
# Add an item with `beehest item add`, then run it with `beehest run <item> --workflow workflow.star`.

load("@beehest//review_fix.star", "is_void", "void_names")

# The gates in a row that may give no verdict before the item stops.
VOID_LIMIT = 3

def capped(step, name, item):
    """Stops the item when a cap ended the agent step. The output `stop` is "turns", "budget" or "context", and the work of a capped run may be half done."""
    if step.stop != "":
        fail("REFUSE: the %s step stopped at the %s cap before it finished. Raise the cap or split the item. A plain beehest resume replays this stop. To start the item again, run beehest resume %s, then beehest cancel %s, then beehest run %s." % (name, step.stop, item.id, item.id, item.id))

def range_head(since, check, item):
    """Returns the head of the range that the review reads. A prompt with an empty end of the range names no diff."""
    if since == "" or check.head == "":
        fail("REFUSE: the review has no range to read, because the run has no start commit or the gate gave no head. Check `base_branch` and `source` in the project file. A plain beehest resume replays this stop. To start the item again, run beehest resume %s, then beehest cancel %s, then beehest run %s." % (item.id, item.id, item.id))
    return check.head

def judged(item, rerun_void):
    """Runs the gate and returns the first result that judged the code. A gate that failed a step is red and judged the code.
    A gate with an unknown step and no failed step is void: the host killed it, or it did not run. It gave no verdict, so the gate runs again.
    After VOID_LIMIT void results in a row the item stops: the code was never judged, and a fix agent would change working code."""
    for _ in range(VOID_LIMIT):
        check = gate(name = "check")  # The gate command is the one in the project file.

        if not rerun_void or not is_void(check):
            return check

    fail("REFUSE: the gate gave no verdict %d times in a row. The steps with no result: %s. The code was not judged. Fix the host or the gate command, then run beehest run %s again." % (VOID_LIMIT, void_names(check), item.id))

def main(item):
    # Every agent step runs in the sandbox with no network: the steps read and edit the work folder, and the gate runs the tests.
    plan = agent(name = "plan", prompt = "prompts/plan.md", model = "sonnet", edits = False, sandbox = sandbox(), inputs = {"item": item})
    capped(plan, "plan", item)

    # since is where the range of each review starts. The base branch gives every commit of the item, also those of an earlier run of the item.
    # The implement step sits behind patched. The true branch is the new code: it reads the facts and gives the implement step the base branch as the input base.
    # A new run, and an open run that did not reach this call, take it. The false branch is the old code, unchanged: a run that already recorded the implement step replays it.
    if patched("implement-base"):
        base = facts().base_branch
        since = "origin/" + base if base else plan.head_sha
        implement = agent(name = "implement", prompt = "prompts/implement.md", model = "sonnet", sandbox = sandbox(), inputs = {"item": item, "plan": plan.text, "base": base})
    else:
        implement = agent(name = "implement", prompt = "prompts/implement.md", model = "sonnet", sandbox = sandbox(), inputs = {"item": item, "plan": plan.text})
        since = plan.head_sha  # this run recorded no facts, and a new facts step would not fit its record
    capped(implement, "implement", item)

    # The rerun of a void gate sits behind patched. A run that already recorded a void gate and the fix step after it replays them as they were.
    rerun_void = patched("void-gate")

    # A pass is one gate, one review and, when the head is not approved, one fix. The loop stops at the first approved head.
    approved = False

    for _ in range(3):
        check = judged(item, rerun_void)
        findings = check.report

        if check.passed:
            review = agent(
                name = "review",
                prompt = "prompts/review.md",
                model = "sonnet",
                pin = check.head,
                outputs = ["verdict"],
                edits = False,
                sandbox = sandbox(),
                inputs = {"item": item, "since": since, "head": range_head(since, check, item)},
            )
            capped(review, "review", item)
            approved = review.verdict == "approve"
            findings = review.text

        if approved:
            break

        fix = agent(name = "fix", prompt = "prompts/fix.md", model = "sonnet", sandbox = sandbox(), inputs = {"item": item, "findings": findings})
        capped(fix, "fix", item)

    # The branch goes into the source repository under the id of the item. An item that used all of its passes is not pushed.
    # The engine pushes the head that the gate and the review saw, so no step of the item needs a credential. With no lease, git takes only a new branch or a fast forward.
    # The push is the last step, so it needs no patched: a run that passed the old command push has ended, and a resume of a run whose push failed starts again at the failed step.
    if approved:
        push(name = "push", branch = item.id, head = check.head, expect = "")
