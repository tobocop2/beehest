# One GitHub issue becomes one draft pull request that an agent other than its author accepted. Nothing is merged: the owner merges.
# Run an item with `beehest run <item> <project> --workflow workflow.star`.

load("@beehest//claims.star", "branch_stop")
load("@beehest//guards.star", "capped", "kept_history", "restart_steps")

# The agent that writes: it does the design, the implementation, the sweep and each fix.
AUTHOR = "sonnet"

# The agent that judges. It has its own session and it changes no file.
REVIEWER = "opus"

# The most rounds of the review loop. A round is one gate and, when the gate passes, one review.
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

def finished(step, name, item):
    """Stops the item when a cap ended the agent step, or when the step rewrote history."""
    capped(step = step, name = name, item = item)
    kept_history(step = step, name = name, item = item)

def publish(item, head):
    """Pushes head to the branch of the item. It is the only push, and the key check runs first, so a key that the check finds never reaches the remote.
    A hit names commits and files, never the key, which the run would record. The push takes a new branch or a fast forward only."""
    found = command(name = "secrets", run = ["sh", "-c", SCAN, "secrets", facts().base_branch, head, "|".join(SECRETS)])
    # A signal gives rc -1, so only 0 passes.
    if found.rc != 0:
        fail("REFUSE: the key check could not read the commits of head %s (code %d): %s. Nothing of it was pushed. %s" % (head, found.rc, found.stderr.strip(), restart_steps(item = item)))
    if found.stdout != "":
        fail("REFUSE: commits of item %s add a line with a key. Nothing of them was pushed. To start again on new commits: close the pull request of the item if it has one, delete its branch, and delete the folder <state>/repos/<project>.lane.%s, which holds the commits with the key. %s Commit and file:\n%s" % (item.id, item.id, restart_steps(item = item), found.stdout))
    push(name = "push", branch = item.id, head = head)

def stop(item, pr, why, findings):
    """Stops the item for the owner."""
    fail("REFUSE: pull request #%d of item %s stays a draft. %s The findings:\n%s\n%s" % (pr, item.id, why, findings, restart_steps(item = item)))

def main(item):
    # The push fails when the branch of the item holds commits that this run does not start with, so such an item stops before the first agent.
    if not branch_stop(name = "start", pulls = True).ok:
        return

    base = facts().base_branch

    design = agent(name = "design", prompt = "prompts/design.md", model = AUTHOR, edits = False, inputs = {"item": item})
    capped(step = design, name = "design", item = item)

    implement = agent(name = "implement", prompt = "prompts/implement.md", model = AUTHOR, inputs = {"item": item, "design": design.text})
    finished(step = implement, name = "implement", item = item)

    # The sweep goes on in the session of the implement step: it reads its own diff and repairs what it finds, before anybody else reads it.
    sweep = agent(name = "sweep", prompt = "prompts/sweep.md", model = AUTHOR, resume = implement.session, inputs = {"item": item, "base": base})
    finished(step = sweep, name = "sweep", item = item)
    # A run that starts on the commits of an earlier run can add none, so the question is what the branch holds, not what this run committed.
    ahead = command(name = "ahead", run = ["git", "rev-list", "--count", "origin/%s..%s" % (base, sweep.head_sha)])
    if ahead.rc != 0 or ahead.stdout.strip() == "0":
        fail("REFUSE: the branch of item %s has no commit to review beyond %s (git rev-list ended with code %d). %s" % (item.id, base, ahead.rc, restart_steps(item = item)))

    publish(item = item, head = sweep.head_sha)
    # forbid_text keeps a key that the issue quotes out of the text of the pull request.
    draft = pr_open(name = "draft", title = item.title, body = item.body, base = base, forbid_text = SECRETS)

    # The review loop. A verdict counts for check.head only: the review starts at that commit (pin) and changes no file.
    for n in range(1, ROUNDS + 1):
        check = gate(name = "check")
        findings = check.report
        if check.passed:
            # An answer with no verdict, or with another word, fails the step. It is no approval.
            review = agent(name = "review", prompt = "prompts/review.md", model = REVIEWER, edits = False, pin = check.head, inputs = {"item": item, "base": base, "head": check.head}, outputs = {"verdict": {"enum": ["approve", "changes"]}, "findings": {"type": "string"}})
            capped(step = review, name = "review", item = item)
            if review.verdict == "approve":
                pr_comment(name = "owner", key = "owner", text = "The gate and the review accepted commit %s. Review and merge this pull request." % check.head)
                return
            findings = review.findings

        # No fix follows the last review, because no review would read it.
        if n == ROUNDS:
            stop(item = item, pr = draft.number, why = "No approval at the round limit of %d." % ROUNDS, findings = findings)

        fix = agent(name = "fix", prompt = "prompts/fix.md", model = AUTHOR, inputs = {"item": item, "findings": findings})
        finished(step = fix, name = "fix", item = item)
        # The same commit is not judged twice: a second answer on it could differ from the first.
        if fix.head_sha == check.head:
            stop(item = item, pr = draft.number, why = "The fix step made no commit.", findings = findings)
        publish(item = item, head = fix.head_sha)
