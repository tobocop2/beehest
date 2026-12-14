# The remediation method, shaped for small local models. The items are GitHub issues of the project, and the result is a draft pull request.
# Every agent step runs OpenCode on a model that lilbee serves. A project moves a step to another model or runner with vars.round.steps.
# The checks of this file carry the rigor: the red test at the base, the gate, mutation, the caller list and narrow review passes. Each prompt holds one task and one output.
# Run an item with `beehest run <item> <project> --workflow workflow.star`.

load("@beehest//review_fix.star", "capped", "is_void", "restart_steps", "void_names")
load("@beehest//hold.star", "hold_item")

# The writer and the reviewer are of two model families, so no model reviews its own work.
# A model is lilbee/ and the key under provider.lilbee.models in the block of `lilbee agent-config opencode`.
WRITER = "lilbee/Qwen3.6-35B-A3B"
REVIEWER = "lilbee/GLM-4.7-Flash"

# The model, the runner and the model family of each agent step. This table is the one place a model is named.
# OpenCode reports no usage, so the pool never picks it: every step names its runner. The reviewer has its own runner and its own lilbee server until tobocop2/lilbee#2207 lands.
STEPS = {
    "plan": {"model": WRITER, "runner": "local", "family": "qwen"},
    "implement": {"model": WRITER, "runner": "local", "family": "qwen"},
    "fix": {"model": WRITER, "runner": "local", "family": "qwen"},
    "review": {"model": REVIEWER, "runner": "local-review", "family": "glm"},
}

# The steps that write code. The review step may not be of the family of one of them.
WRITER_STEPS = ["plan", "implement", "fix"]

# The fix rounds of one item. A head that still has findings after them goes on hold.
FIX_ROUNDS = 3

# The most callers that one change may reach. A small reviewer cannot judge more, so a larger change goes on hold.
MAX_SITES = 12

# The most rules of vars.round.conventions. Each rule is one yes or no question in one review pass.
MAX_CONVENTIONS = 10

# The gates in a row that may give no verdict before the item stops.
VOID_LIMIT = 3

# The review passes that run on every head. Each one asks one question. The pass `caller` runs once for each caller.
PASSES = ["test-truth", "scope", "general"]

# The files that the plan step may change: Go tests and their test data.
TEST_PATHS = ["**/*_test.go", "**/testdata/**"]

# The command that lists the callers of each Go function that the branch changes. It runs on the build host, where the gate runs, because gopls loads packages through the go command.
# The workflow adds the base ref as the last word. The last line of the output is one JSON list. Each member has the keys function, file, caller_file, caller_line and caller_body.
# TODO(#1683): the command does not exist yet. Replace the placeholder name with the gopls step when the issue lands.
CALLERS_COMMAND = ["go-callers", "--json"]

# The lines of the mutation contract (docs/design/workflow-files.md, "The mutation step of examples/remediation/").
MUTATION_PREFIX = "mutation-pr: "
MUTATION_END = "mutation-pr: end "
MUTATION_LIVED = "mutation-pr: lived "
FINDING_PREFIX = "finding: "

# The options of every hold. The owner stops the item, or lets it go on past the check that held it.
STOP = "stop"
GO_ON = "go on"

def refuse(key, text):
    fail("REFUSE: vars.round.%s of the project file %s" % (key, text))

def round_steps(block):
    """Returns every step of STEPS with the override of vars.round.steps. A step that sets a model or a runner names its family."""
    if type(block) != "dict":
        refuse("steps", "is %r. Write a dict from a step name to {\"model\": text, \"runner\": text, \"family\": text}." % (block,))

    steps = {name: dict(STEPS[name]) for name in STEPS}
    for name in block:
        if name not in STEPS:
            refuse("steps." + name, "is not a step. The steps are: %s." % ", ".join(sorted(STEPS)))

        entry = block[name]
        if type(entry) != "dict":
            refuse("steps." + name, "is %r. Write a dict with a model, a runner and a family." % (entry,))

        for field in entry:
            if field not in ["model", "runner", "family"] or type(entry[field]) != "string":
                refuse("steps.%s.%s" % (name, field), "is not a text field of a step. The fields are model, runner and family.")

        if ("model" in entry or "runner" in entry) and "family" not in entry:
            refuse("steps.%s.family" % name, "is missing. A step that sets a model or a runner names the family of its model.")

        steps[name].update(entry)

    for name in WRITER_STEPS:
        if steps["review"]["family"].strip().lower() == steps[name]["family"].strip().lower():
            refuse("steps.review.family", "is the family of the %s step. Review on another family of models." % name)

    return steps

def conventions_of(block):
    """Returns the rules of vars.round.conventions: at most MAX_CONVENTIONS texts, each one a yes or no question."""
    rules = block.get("conventions", [])
    if type(rules) != "list" or len(rules) > MAX_CONVENTIONS or [r for r in rules if type(r) != "string" or r.strip() == ""] != []:
        refuse("conventions", "is %r. Write a list of at most %d rules, each one a text that a reviewer answers with yes or no." % (rules, MAX_CONVENTIONS))

    return rules

def mutation_command(project):
    """Returns vars.mutation_command: the command of the mutation tool, a list of words. It is read before any agent starts."""
    words = project.vars.get("mutation_command")
    if type(words) != "list" or len(words) == 0 or [w for w in words if type(w) != "string" or w == ""] != []:
        fail("REFUSE: vars.mutation_command of the project file is %r. Set it to the command of the mutation tool, a list of words such as [\"sh\", \"scripts/mutation-pr.sh\"]." % (words,))

    return words

def call(name, steps, item, **kwargs):
    """Runs one agent step on the model and the runner of its table entry, and stops the item when a cap ended it."""
    entry = steps[name.split("-")[0]]
    result = agent(name = name, model = entry["model"], runner = entry["runner"], **kwargs)
    capped(result, name, item)
    return result

def hold(item, name, question, recommendation):
    """Puts the item on hold and returns True when the owner lets it go on. The answer stop ends the item."""
    held = hold_item(name = name, id = item.id, raw = json.encode({"question": question, "options": [STOP, GO_ON], "recommendation": recommendation}))
    if held.answer == STOP:
        fail("REFUSE: the owner stopped the item at the hold %s: %s %s" % (name, question, restart_steps(item)))

    return True

def judged(item, n):
    """Runs the gate and returns the first result that judged the code. A gate with an unknown step and no failed step gave no verdict, so it runs again."""
    for _ in range(VOID_LIMIT):
        check = gate(name = "check-%d" % n)
        if not is_void(check):
            return check

    fail("REFUSE: the gate gave no verdict %d times in a row. The steps with no result: %s. Fix the host or the gate command. %s" % (VOID_LIMIT, void_names(check), restart_steps(item)))

def go_word(text, first):
    """Reports whether text is one Go name that starts with first, such as TestParse_RefusesEmpty."""
    if not text.startswith(first) or len(text) > 200:
        return False

    return [c for c in text.elems() if not (c.isalnum() or c == "_")] == []

def go_package(text):
    """Reports whether text is one package path of the module, such as ./internal/flow."""
    if not text.startswith("./") or ".." in text or len(text) > 200:
        return False

    return [c for c in text.elems() if not (c.isalnum() or c in "_-./")] == []

def red_at_base(item, plan):
    """Runs the acceptance test of the plan on the build host. The plan step changed only test files, so its head is the base with the new test: the test must fail there."""
    if not go_word(plan.test, "Test") or not go_package(plan.package):
        fail("REFUSE: the plan names the test %r in the package %r. A test is one Go name that starts with Test, and a package is a path such as ./internal/flow. %s" % (plan.test, plan.package, restart_steps(item)))

    # The words go to sh as arguments, never into the script text, so no output of the model becomes shell code.
    script = "export PATH=$HOME/go/bin:/usr/local/go/bin:$PATH && exec go test -count=1 -run \"$1\" \"$2\""
    red = gate(name = "red-at-base", run = ["sh", "-c", script, "red-at-base", "^" + plan.test + "$", plan.package], host = "build")
    if red.passed:
        hold(item, "red-at-base", "The test %s passes at the base, so it does not test the item." % plan.test, "Stop, and file the item again with the behavior that is wrong.")

def admit(item, plan, block):
    """Runs `remedy admit impl` before the implement step, the same command as examples/remediation, when the round keeps a ledger (vars.round.ledger_dir)."""
    ledger = block.get("ledger_dir", "")
    if ledger == "":
        return

    command(
        name = "admit-implement",
        run = ["remedy", "admit", "impl", "--lane", "implement", "--key", item.id, "--state", ledger, "--mechanism", "implement", "--acceptance", block.get("acceptance", ""), "--base-result", block.get("base_result", "")] + (["--new-behavior"] if plan.new_behavior != "no" else []),
        stop_on_rc = [1, 2],
    )

def check_mutation(words, base, n):
    """Runs the mutation command on the changed lines and returns the findings as a list. An empty list means the head is clean.
    Exit code 0 passes only when the log ends with the end marker and reports no lived mutant."""
    run = command(name = "mutation-%d" % n, run = words + [base], host = "build", slots = "mutation")
    lines = [line.strip() for line in run.stdout.split("\n") if line.strip() != ""]
    marks = [line for line in lines if line.startswith(MUTATION_PREFIX)]
    if run.rc == 0 and run.stderr.strip() == "" and len(marks) > 0 and marks[-1].startswith(MUTATION_END) and [m for m in marks if m.startswith(MUTATION_LIVED)] == []:
        return []

    found = [line[len(FINDING_PREFIX):] for line in lines if line.startswith(FINDING_PREFIX)]
    if len(found) > 0:
        return found

    return ["The mutation run failed with exit code %d and no finding line. Read its log: %s" % (run.rc, " | ".join(lines[-5:] + [run.stderr.strip()]))]

def callers(base, n):
    """Lists the callers of each Go function that the branch changes. TODO(#1683): the command is a placeholder."""
    run = command(name = "callers-%d" % n, run = CALLERS_COMMAND + [base], host = "build")
    lines = [line for line in run.stdout.split("\n") if line.strip() != ""]
    if run.rc != 0 or len(lines) == 0:
        return None

    return json.decode(lines[-1])

def review(item, steps, plan, head, base, rules, sites):
    """Runs the narrow review passes on the reviewer model, pinned to the head that the gate saw. Returns the findings, one text each."""
    asks = [(name, {}) for name in PASSES]
    if len(rules) > 0:
        asks.append(("conventions", {"conventions": rules}))

    asks += [("caller", {"site": site}) for site in sites]

    findings = []
    for name, extra in asks:
        inputs = {"item": item, "plan": plan.plan, "test": plan.test, "base": base}
        inputs.update(extra)
        r = call(
            "review-" + name,
            steps,
            item,
            prompt = "prompts/review/%s.md" % name,
            pin = head,
            edits = False,
            outputs = {"verdict": {"enum": ["yes", "no"]}, "finding": {"type": "string"}},
            output_tries = 2,
            inputs = inputs,
        )
        if r.verdict != "yes":
            findings.append("%s: %s" % (name, r.finding))

    return findings

def main(item):
    project = facts()
    block = project.vars.get("round", {})
    steps = round_steps(block.get("steps", {}))
    rules = conventions_of(block)
    mutation = mutation_command(project)
    base = "origin/" + project.base_branch

    # 1. The plan: one acceptance test and a short plan. Only test files may change.
    plan = call(
        "plan",
        steps,
        item,
        prompt = "prompts/plan.md",
        allow_paths = TEST_PATHS,
        outputs = {
            "size": {"enum": ["ok", "too-big"]},
            "test": {"type": "string"},
            "package": {"type": "string"},
            "plan": {"type": "string"},
            "new_behavior": {"enum": ["yes", "no"]},
        },
        output_tries = 2,
        inputs = {"item": item},
    )
    if plan.size == "too-big":
        hold(item, "too-big", "The plan step says the item needs more than one test or more than one area: %s" % plan.plan, "Stop, and split the item into items of one test each.")

    # 2. The test must fail at the base, then the admission check of the method runs.
    red_at_base(item, plan)
    admit(item, plan, block)

    # 3. The implement step gets the item, the plan and what lilbee finds.
    call("implement", steps, item, prompt = "prompts/implement.md", inputs = {"item": item, "plan": plan.plan, "test": plan.test, "package": plan.package})

    sites_held = False
    findings = []
    for n in range(FIX_ROUNDS + 1):
        # 4. No model judges first: the gate, then mutation on the changed lines.
        check = judged(item, n)
        findings = [] if check.passed else ["gate: " + check.report]
        if check.passed:
            findings = check_mutation(mutation, base, n)

        if findings == []:
            # 5. The callers of each changed function, from the language tooling.
            sites = callers(base, n)
            if sites == None:
                hold(item, "callers-%d" % n, "The caller list could not be read, so no caller pass can run.", "Stop, and fix the caller command on the build host.")
                sites = []

            if len(sites) > MAX_SITES and not sites_held:
                sites_held = hold(item, "sites", "The change reaches %d callers, more than %d." % (len(sites), MAX_SITES), "Stop, and split the item, or move the review step to a larger model with vars.round.steps.")

            # 6. The narrow review on the other model family.
            findings = review(item, steps, plan, check.head, base, rules, sites)

        if findings == []:
            # 8. The engine pushes the head that the gate and the review saw, then opens a draft pull request.
            push(name = "push", branch = item.id, head = check.head, expect = "")
            closing = "\n\nCloses #%s" % item.id if item.id.isdigit() else ""
            pr_open(name = "open", title = item.title, body = plan.plan + closing, base = project.base_branch)
            return

        if n == FIX_ROUNDS:
            break

        # 7. The fix starts in a fresh context with the open findings only.
        call("fix-%d" % n, steps, item, prompt = "prompts/fix.md", inputs = {"item": item, "plan": plan.plan, "findings": findings})

    # The answer go on pushes the last gated head as a draft, and the body lists the open findings.
    hold(item, "fix-rounds", "The head still has %d findings after %d fix rounds: %s" % (len(findings), FIX_ROUNDS, " | ".join(findings)), "Stop, and split the item or move the fix step to a larger model with vars.round.steps.")
    push(name = "push", branch = item.id, head = check.head, expect = "")
    pr_open(name = "open", title = item.title, body = plan.plan + "\n\nOpen findings:\n" + "\n".join(["- " + f for f in findings]), base = project.base_branch)
