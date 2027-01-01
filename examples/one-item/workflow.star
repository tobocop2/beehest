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

# The three forms of key that the check knows: an AWS access key id, a private key in PEM form and a classic GitHub token.
# It finds no other form, such as a fine-grained token or a PGP private key block, and it reads no commit message.
SECRETS = ["AKIA[0-9A-Z]{16}", "-----BEGIN [A-Z ]*PRIVATE KEY-----", "gh[pousr]_[A-Za-z0-9]{36}"]

# Prints "<commit> <file>" for each file in which a commit of origin/$1..$2 adds a line that matches $3.
# git shows one diff for each parent of a commit, and a line is added when each of those diffs adds it. So one rule reads a merge of any number of parents and an ordinary commit.
# It is not the combined diff of git, which shows no line of a binary file.
SCAN = r"""
export LC_ALL=C
# The line scan-end reaches awk only when git ended well and grep passed on all of its output. With no scan-end, awk exits 2.
{ git -c core.quotePath=false log -p -U0 --text -M --diff-merges=separate --no-color --no-ext-diff --no-textconv --src-prefix=a/ --dst-prefix=b/ --format='commit %h %p' "origin/$1..$2" && echo scan-end; } |
  grep -a -E -e '^(commit |scan-end$|diff |\+\+\+ |@@)' -e "^\+.*($3)" |
  awk '
    $0 == "scan-end" { whole = 1; next }
    /^commit / { commit = $2; parents = NF > 2 ? NF - 2 : 1; diff++; hunk = 0; next }
    /^diff / { hunk = 0; next }
    /^@@/ { hunk = 1; next }
    !hunk && /^\+\+\+ / { file = substr($0, 7); sub(/\t$/, "", file); next }
    hunk && /^\+/ && !seen[diff, commit, file, $0]++ && ++adds[commit, file, $0] == parents && !said[commit, file]++ { print commit " " file }
    END { if (!whole) exit 2 }
  '
"""

def secrets(check, item):
    """A check of this project: no commit of the item adds a line with a key, also when a later commit removes the line. A key that the base holds passes.
    A hit stops the item: the branch is on the remote already, and no new commit takes a key out of its history. The text names commits and files, never the key, which the run would record."""
    found = command(name = "secrets", run = ["sh", "-c", SCAN, "secrets", facts().base_branch, check.head, "|".join(SECRETS)], at = "")
    # A signal gives rc -1, so only 0 passes.
    if found.rc != 0:
        fail("REFUSE: the key check could not read the commits of head %s (code %d): %s" % (check.head, found.rc, found.stderr.strip()))
    if found.stdout != "":
        fail("REFUSE: commits of this item add a line with a key. Revoke each key: the branch is on the remote, and its history keeps the key. Close the pull request, delete the branch of the item, and delete the folder <state>/repos/<project>.lane.%s, or the next run starts on the same commits. %s Commit and file:\n%s" % (item.id, restart_steps(item), found.stdout))
    return ""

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
    loop = review_fix(item, sweep, "prompts/review.md", "prompts/fix.md", base = base, steps = STEPS, rounds = ROUNDS, design_prompt = "prompts/design.md", checks = [lambda check: secrets(check, item)], push_branch = item.id)

    # The stop for the owner. The loop ends with no approval at the round limit, at a reject, or when its design step wants another design.
    if loop.exhausted or loop.design != None or loop.verdict != "approve":
        reason = "the round limit of %d" % ROUNDS if loop.exhausted else "its design step: %s" % loop.design.reason if loop.design != None else "the review"
        open = "\n".join(["- %s: %s" % (f["path"], f["text"]) for f in loop.ledger if f["state"] == "open"]) or "No finding of a review: the gate or a check refused the last candidate."
        fail("REFUSE: pull request #%d of item %s stays a draft. The review loop stopped with no approval at %s. The open findings:\n%s\n%s" % (draft.number, item.id, reason, open, restart_steps(item)))

    pr_comment(name = "owner", key = "owner", text = "The gate, the checks and the review accepted commit %s. Review and merge this pull request." % loop.head)
