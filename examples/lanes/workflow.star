# The lanes model: one coordinator reads a small queue and runs each item as its own child run, at most LANE_CAP at once.
# The body of the parent item is the queue. Each line is a number, a tab and a slug, such as "4549<TAB>word-list-columns".
# Add the parent with `beehest item add`, then run it with `beehest run <item> <project> --workflow workflow.star`.

load("@beehest//handoff.star", "handoff_agent")

# The most child runs that the coordinator keeps open. Set agents.max_concurrent to the same number in config/runners.star: the engine queue holds the same cap.
LANE_CAP = 4

# An implement step stops at this share of the context window, and a fresh step takes over from a note of the stopped step. It does so at most HANDOFF_LIMIT times.
CONTEXT_PERCENT = 70
HANDOFF_LIMIT = 2

# A bound for the loop, because Starlark has no while.
MAX_PASSES = 200

def lane(kind, row):
    """The name of a child run, built from its kind and its item: implement-4549-word-list-columns."""
    return "%s-%s-%s" % (kind, row[0], row[1])

def queue_rows(item):
    """The queue: one [number, slug] row for each line of the body of the parent item. A bad line refuses the whole queue."""
    rows = []
    for n, line in enumerate(item.body.splitlines()):
        fields = line.split("\t")
        if len(fields) != 2 or fields[0].strip() == "" or fields[1].strip() == "":
            fail("REFUSE: line %d of the queue needs a number, a tab and a slug." % (n + 1))
        rows.append([fields[0].strip(), fields[1].strip()])
    return rows

def implement(item):
    """Child run of kind implement. It builds, tests in the host slot, and starts an independent review run at the pinned head."""
    work = handoff_agent(
        item = item,
        left = {"left": HANDOFF_LIMIT},
        limit = HANDOFF_LIMIT,
        name = "implement",
        max_context_percent = CONTEXT_PERCENT,
        prompt = "prompts/implement.md",
        model = "sonnet",
        sandbox = sandbox(),
        inputs = {"item": item},
    )
    if work.stop != "" or not work.committed:
        fail("REFUSE: the implement step of %s stopped at %r before it made a commit. Split the item." % (item.id, work.stop))

    # The host runs one test job at a time (slots = {"test": 1} in project.star), so four lanes never overload it.
    tested = command(name = "test", run = ["make", "test"], host = "build", slots = "test", failure = "return")
    if tested.rc != 0:
        fail("REFUSE: the tests of %s failed. The output is in the step test." % item.id)

    # The review is a separate run. The body of its item is the head to judge, so the reviewer never sees a later commit.
    made = item_create(name = "review-item", key = "review-" + item.title.removeprefix("implement-"), title = "Review: " + item.title, body = work.head_sha, parent = item.id)
    gather(spawn(items = [made.id], entry = "review", name = "review"), name = "review")

def review(item):
    """Child run of kind review. It reads the pinned head and cannot edit. Set REVIEW_RUNNER to a login other than the one that implemented."""
    args = {}
    if env("REVIEW_RUNNER", default = "") != "":
        args["runner"] = env("REVIEW_RUNNER")
    judged = agent(
        name = "review",
        prompt = "prompts/review.md",
        model = "opus",
        pin = item.body.strip(),
        outputs = ["verdict"],
        edits = False,
        sandbox = sandbox(),
        inputs = {"item": item},
        **args
    )
    if judged.stop != "":
        fail("REFUSE: the review stopped at the %s cap before it gave a verdict." % judged.stop)
    if judged.verdict != "approve":
        fail("REFUSE: the review did not approve the head %s." % item.body.strip())

def main(item):
    todo = []
    for row in queue_rows(item):
        name = lane("implement", row)
        todo.append(item_create(name = "make-" + name, key = name, title = name, body = "Issue %s: %s" % (row[0], row[1]), parent = item.id).id)

    live = []
    for n in range(MAX_PASSES):
        if len(todo) == 0 and len(live) == 0:
            break
        take = todo[:LANE_CAP - len(live)]
        todo = todo[len(take):]
        if len(take) > 0:
            live = live + spawn(items = take, entry = "implement", name = "lanes-%d" % n).runs

        # The coordinator waits for any run to end, then fills the free lane in the next pass.
        ended = [e.outcome for e in first_of(runs = live, name = "wait-%d" % n).runs]
        gone = [e.item for e in ended]
        live = [r for r in live if r.item not in gone]
        for e in ended:
            if not e.ok:
                item_comment(name = "failed-%d-%s" % (n, e.item), id = e.item, key = "failed", text = "The run of this item failed: %s" % e.error)
