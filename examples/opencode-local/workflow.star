# A workflow whose agent steps run OpenCode on a local model that lilbee serves. No hosted model account is needed.
# The items are GitHub issues, and the result is a draft pull request. Run an item with `beehest run <item> <project> --workflow workflow.star`.

load("@beehest//claims.star", "branch_stop")
load("@beehest//hold.star", "HOLD_ASKS", "hold_unmoved")
load("@beehest//review_fix.star", "is_void", "void_names")

# The model of every agent step: lilbee/ and the key under provider.lilbee.models in the OpenCode config. The line `Model:` of the README names the same key.
MODEL = "lilbee/unsloth/Qwen3-Coder-30B-A3B-Instruct-GGUF/Qwen3-Coder-30B-A3B-Instruct-Q4_K_M.gguf"

# The runner of runners.star. Every agent call names it, so a runner of another agent in that file takes no step.
RUNNER = "local"

# The branch that the pull request targets. Set BASE when the base_branch of the project is not main.
BASE = env("BASE", default = "main")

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

def judged(item):
    """Runs the gate and returns the first result that judged the code. A gate that failed a step is red and judged the code.
    A gate with an unknown step and no failed step is void: the host killed it, or it did not run. It gave no verdict, so the gate runs again.
    After VOID_LIMIT void results in a row the item stops: the code was never judged, and a fix step would change working code."""
    for _ in range(VOID_LIMIT):
        check = gate(name = "check")  # The gate command is the one in the project file.

        if not is_void(check):
            return check

    fail("REFUSE: the gate gave no verdict %d times in a row. The steps with no result: %s. The code was not judged. Fix the host or the gate command. Then run beehest cancel %s, then beehest run %s, which starts again from the first step." % (VOID_LIMIT, void_names(check), item.id, item.id))

# The first answer to a fix that made no commit.
AGAIN = "check the commit again"

def fixed(item, check, findings, attempt):
    """Runs the fix agent of the pass `attempt`. A fix that made no commit leaves the commit that was judged already, so the owner chooses: check the commit again, answer the agent, or stop.
    An answer starts another fix, up to HOLD_ASKS times. No check follows the last pass, so there is no question then.
    The question sits behind patched: a run that is past the fix goes on as it was recorded."""
    for asks in range(HOLD_ASKS + 1):
        fix = agent(name = "fix", prompt = "prompts/fix.md", runner = RUNNER, model = MODEL, sandbox = sandbox(), inputs = {"item": item, "findings": findings})
        capped(fix, "fix", item)
        if attempt == PASSES - 1 or fix.head_sha != check.head or fix.uncommitted != "" or not patched("unmoved-%d-%d" % (attempt, asks)):
            return
        asked = hold_unmoved("unmoved-%d-%d" % (attempt, asks), item.id, fix, check, AGAIN)
        if asked.stop:
            fail("REFUSE: the fix step made no commit for item %s, and the owner stopped the run. A plain beehest resume replays this stop. To start the item again, run beehest resume %s, then beehest cancel %s, then beehest run %s." % (item.id, item.id, item.id, item.id))
        if asked.text == "":
            return
        findings = asked.text + "\n\n" + findings
    fail("REFUSE: the fix step made no commit for item %s, also after %d answers. A plain beehest resume replays this stop. To start the item again, run beehest resume %s, then beehest cancel %s, then beehest run %s." % (item.id, HOLD_ASKS, item.id, item.id, item.id))

def main(item):
    # The push at the end fails when the branch of the item on the remote holds commits that this run does not start with. Such an item stops here, before the first agent.
    if not branch_stop(name = "start", pulls = True).ok:
        return

    # Every agent step runs in the sandbox with no network list: OpenCode reaches the model server on the loopback address.
    plan = agent(name = "plan", prompt = "prompts/plan.md", runner = RUNNER, model = MODEL, sandbox = sandbox(), edits = False, inputs = {"item": item})
    capped(plan, "plan", item)

    base = facts().base_branch
    # The range of each review starts at the base branch, so it holds every commit of the item, also those of an earlier run of the item.
    since = "origin/" + base if base else plan.head_sha
    implement = agent(name = "implement", prompt = "prompts/implement.md", runner = RUNNER, model = MODEL, sandbox = sandbox(), inputs = {"item": item, "plan": plan.text, "base": base})
    capped(implement, "implement", item)

    # A pass is one gate, one review and, when the head is not approved, one fix. The loop stops at the first approved head.
    approved = False

    for attempt in range(PASSES):
        check = judged(item)
        findings = check.report

        if check.passed:
            review = agent(
                name = "review",
                prompt = "prompts/review.md",
                runner = RUNNER,
                model = MODEL,
                sandbox = sandbox(),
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

        fixed(item, check, findings, attempt)

    # The engine pushes the head that the gate and the review saw, so no step of the item needs a credential, and then opens a draft pull request.
    # An item that used all of its passes is not pushed.
    if approved:
        push(name = "push", branch = item.id, head = check.head, expect = "")
        pr_open(name = "open", title = item.title, body = item.body, base = BASE)
