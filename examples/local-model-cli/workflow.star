# One small item on a model of your own machine: an agent writes the change, the gate judges it, a second agent reviews it, and the engine pushes the branch.
# The project file names the runner and the model in `vars`, so this file is the same for Codex and for Gemini.

load("@beehest//claims.star", "branch_stop")

def main(item):
    # The push at the end fails when the branch of the item on the remote holds commits that this run does not start with. Such an item stops here, before the first agent.
    if not branch_stop(name = "start").ok:
        return

    chosen = facts().vars
    base = facts().base_branch
    work = agent(name = "implement", prompt = "prompts/implement.md", model = chosen["model"], runner = chosen["runner"], outputs = ["commit_subject"], output_tries = 3, inputs = {"item": item})  # a small model often leaves the message out
    if work.stop != "":
        fail("The implement step stopped at the %s cap before it finished." % work.stop)

    check = gate(name = "check")  # The gate command is the one in the project file.
    if not check.passed:
        fail("The gate does not pass:\n" + check.report)

    # The review reads the diff as text, so it needs no shell. A Gemini step that may not edit has none.
    diff = command(name = "diff", run = ["git", "diff", "origin/" + base + "..." + check.head])
    review = agent(
        name = "review",
        prompt = "prompts/review.md",
        model = chosen["model"],
        runner = chosen["runner"],
        pin = check.head,
        edits = False,
        outputs = ["verdict"],
        output_tries = 3,  # a small model often ends a turn with no verdict
        inputs = {"item": item, "diff": diff.stdout},
    )
    if review.verdict != "approve":
        fail("The review did not approve the change:\n" + review.text)

    push(name = "push", branch = item.id, head = check.head, expect = "")
