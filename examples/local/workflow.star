# A workflow for a project with no tracker and no forge: the items are in local.db, and the result is a branch in the source repository.
# Add an item with `beehest item add`, then run it with `beehest run <item> --workflow workflow.star`.

load("@beehest//claims.star", "branch_stop")
load("@beehest//hold.star", "HOLD_ASKS", "hold_unmoved")
load("@beehest//review_fix.star", "is_void", "void_names")

# The model of every agent step, by the name that your agent uses.
MODEL = "sonnet"

# The runner of every agent step. Empty text lets beehest pick a runner of runners.star.
RUNNER = ""

# The gates in a row that may give no verdict before the item stops.
VOID_LIMIT = 3

# The most passes of an item: a gate, a review and a fix.
PASSES = 3

def capped(step, name, item):
    """Stops the item when a cap ended the agent step. The output `stop` is "turns", "budget" or "context", and the work of a capped run may be half done."""
    if step.stop != "":
        fail("REFUSE: the %s step stopped at the %s cap before it finished. Raise the cap or split the item. A plain beehest resume replays this stop. To start the item again, run beehest resume %s, then beehest cancel %s, then beehest run %s." % (name, step.stop, item.id, item.id, item.id))

def range_head(since, check, item):
    """Returns the head of the range that the review reads. A prompt with an empty end of the range names no diff."""
    if since == "" or check.head == "":
        fail("REFUSE: the review has no range to read, because the run has no start commit or the gate gave no head. Check `base_branch` and `source` in the project file. A plain beehest resume replays this stop. To start the item again, run beehest resume %s, then beehest cancel %s, then beehest run %s." % (item.id, item.id, item.id))
    return check.head

def again(item):
    """The text that ends a stop: the three commands that start the item again."""
    return "A plain beehest resume replays this stop. To start the item again, run beehest resume %s, then beehest cancel %s, then beehest run %s." % (item.id, item.id, item.id)

def commits(name, since):
    """Returns the number of commits that the second end of the range has and the first end does not, as text. It is empty when git cannot read the range."""
    return command(name = name, run = ["git", "rev-list", "--count", since]).stdout.strip()

def on_old_base(base, check):
    """Returns True when the head of the item is a commit that the base branch had before its history changed. Git finds it in the log of the fetched branch."""
    fork = command(name = "fork", run = ["git", "merge-base", "--fork-point", "origin/" + base, "HEAD"]).stdout.strip()
    return fork != "" and fork == check.head

def made_commits():
    """Returns True when the log of the item branch shows a commit that the item made. The log stays when beehest removes the worktree, and it is empty after git expired it."""
    return command(name = "made", run = ["git", "log", "-g", "-E", "--grep-reflog=^(commit|cherry-pick|revert|am)", "--format=%H", "@{0}"]).stdout.strip() != ""

def start_gate(item):
    """Stops the item when the gate does not pass before any change, so no agent starts on a repository that the gate cannot judge.
    An item with no commit of its own first moves forward to the present base, so a repair on the base counts. An item with commits of its own is never moved,
    and a red gate on it goes on: an earlier run of the item made those commits."""
    check = gate(name = "start")
    if check.passed:
        return
    base = facts().base_branch
    command(name = "fetch", run = ["git", "fetch", "-q", "origin", base], retries = 2, backoff = "2s")
    own = commits("own", "origin/" + base + "..HEAD")
    if own == "0" and commits("behind", "HEAD..origin/" + base) != "0":
        command(name = "forward", run = ["git", "merge", "-q", "--ff-only", "origin/" + base])
        check = gate(name = "start")
        if check.passed:
            return
    # The check of a changed base sits behind patched: an open run that already went past its start gate replays with none.
    if own != "0" and patched("changed-base") and on_old_base(base, check) and not made_commits():
        folder = command(name = "folder", run = ["git", "rev-parse", "--show-toplevel"]).stdout.strip()
        fail("REFUSE: the gate does not pass, and the history of %s changed after item %s started. Git shows no commit that the item made, and the item cannot move to the new history. No agent started. %s\nCorrect the gate on %s if it still fails there. Then add a new item with beehest item add, and run that item. If this item had work of its own, that work is at commit %s in %s." % (base, item.id, check.report, base, check.head, folder))
    if own != "0" and not is_void(check):
        return
    fail("REFUSE: the gate does not pass on %s, before any change. No agent started. %s\nCorrect `gate` and `test_report` in the project file, or commit the files that the gate needs. %s\nIf this item must repair the gate itself, remove the start gate from workflow.star." % (base, check.report, again(item)))

def committed(step, name, item):
    """Stops the item when the step left changes and wrote no commit message: beehest made no commit, and the gate judges only commits."""
    if step.uncommitted != "" and step.commit_subject == "":
        folder = command(name = "folder", run = ["git", "rev-parse", "--show-toplevel"]).stdout.strip()
        fail("REFUSE: the %s step left changes in %s and wrote no commit message. Commit them or discard them there. %s" % (name, folder, again(item)))

def judged(item, rerun_void):
    """Runs the gate and returns the first result that judged the code. A gate that failed a step is red and judged the code.
    A gate with an unknown step and no failed step is void: the host killed it, or it did not run. It gave no verdict, so the gate runs again.
    After VOID_LIMIT void results in a row the item stops: the code was never judged, and a fix agent would change working code."""
    for _ in range(VOID_LIMIT):
        check = gate(name = "check")  # The gate command is the one in the project file.

        if not rerun_void or not is_void(check):
            return check

    fail("REFUSE: the gate gave no verdict %d times in a row. The steps with no result: %s. The code was not judged. Fix the host or the gate command. Then run beehest cancel %s, then beehest run %s, which starts again from the first step." % (VOID_LIMIT, void_names(check), item.id, item.id))

# The first answer to a fix that made no commit.
AGAIN = "check the commit again"

def fixed(item, check, findings, attempt, gated):
    """Runs the fix agent of the pass `attempt`. A fix that made no commit leaves the commit that was judged already, so the owner chooses: check the commit again, answer the agent, or stop.
    An answer starts another fix, up to HOLD_ASKS times. No check follows the last pass, so there is no question then.
    The question sits behind patched: a run that is past the fix goes on as it was recorded."""
    for asks in range(HOLD_ASKS + 1):
        fix = agent(name = "fix", prompt = "prompts/fix.md", model = MODEL, runner = RUNNER, inputs = {"item": item, "findings": findings})
        capped(fix, "fix", item)
        if gated:
            committed(fix, "fix", item)
        if attempt == PASSES - 1 or fix.head_sha != check.head or fix.uncommitted != "" or not patched("unmoved-%d-%d" % (attempt, asks)):
            return
        asked = hold_unmoved("unmoved-%d-%d" % (attempt, asks), item.id, fix, check, AGAIN)
        if asked.stop:
            fail("REFUSE: the fix step made no commit for item %s, and the owner stopped the run. %s" % (item.id, again(item)))
        if asked.text == "":
            return
        findings = asked.text + "\n\n" + findings
    fail("REFUSE: the fix step made no commit for item %s, also after %d answers. %s" % (item.id, HOLD_ASKS, again(item)))

def main(item):
    # The push at the end fails when the branch of the item on the remote holds commits that this run does not start with. Such an item stops here, before the first agent.
    if not branch_stop(name = "start").ok:
        return

    # The start gate sits behind patched. A run that already recorded its plan step replays with no start gate.
    gated = patched("start-gate")
    if gated:
        start_gate(item)

    # The project file turns the sandbox on for every agent step: the steps read and edit the work folder, and the gate runs the tests.
    plan = agent(name = "plan", prompt = "prompts/plan.md", model = MODEL, runner = RUNNER, edits = False, inputs = {"item": item})
    capped(plan, "plan", item)

    # since is where the range of each review starts. The base branch gives every commit of the item, also those of an earlier run of the item.
    # The implement step sits behind patched. The true branch is the new code: it reads the facts and gives the implement step the base branch as the input base.
    # A new run, and an open run that did not reach this call, take it. The false branch is the old code, unchanged: a run that already recorded the implement step replays it.
    if patched("implement-base"):
        base = facts().base_branch
        since = "origin/" + base if base else plan.head_sha
        implement = agent(name = "implement", prompt = "prompts/implement.md", model = MODEL, runner = RUNNER, inputs = {"item": item, "plan": plan.text, "base": base})
    else:
        implement = agent(name = "implement", prompt = "prompts/implement.md", model = MODEL, runner = RUNNER, inputs = {"item": item, "plan": plan.text})
        since = plan.head_sha  # this run recorded no facts, and a new facts step would not fit its record
    capped(implement, "implement", item)

    # The checks of the commits of a step sit behind the same patched call: an open run of an older build replays with none.
    if gated:
        committed(implement, "implement", item)
        if commits("changed", since + "..HEAD") == "0":
            fail("REFUSE: the implement step changed nothing, so item %s has no commit to review or push. %s" % (item.id, again(item)))

    # The rerun of a void gate sits behind patched. A run that already recorded a void gate and the fix step after it replays them as they were.
    rerun_void = patched("void-gate")

    # A pass is one gate, one review and, when the head is not approved, one fix. The loop stops at the first approved head.
    approved = False

    for attempt in range(PASSES):
        check = judged(item, rerun_void)
        findings = check.report

        if check.passed:
            review = agent(
                name = "review",
                prompt = "prompts/review.md",
                model = MODEL,
                runner = RUNNER,
                pin = check.head,
                outputs = ["verdict"],
                edits = False,
                inputs = {"item": item, "since": since, "head": range_head(since, check, item)},
            )
            capped(review, "review", item)
            approved = review.verdict == "approve"
            findings = review.text

        if approved:
            break

        fixed(item, check, findings, attempt, gated)

    # The branch goes into the source repository under the id of the item. An item that used all of its passes is not pushed.
    # The engine pushes the head that the gate and the review saw, so no step of the item needs a credential. With no lease, git takes only a new branch or a fast forward.
    # The push is the last step, so it needs no patched: a run that passed the old command push has ended, and a resume of a run whose push failed starts again at the failed step.
    if not approved:
        fail("REFUSE: the gate or the review did not accept item %s after %d passes, so no branch was pushed. The findings of the last pass:\n%s\nA plain beehest resume replays this stop. To start the item again, run beehest resume %s, then beehest cancel %s, then beehest run %s." % (item.id, PASSES, findings, item.id, item.id, item.id))
    push(name = "push", branch = item.id, head = check.head, expect = "")
