# The queue of the open work of a project: one row for each open item with its state, the open pull requests, and the free slots.
# The library reads with item_list, pr_list and run_read, with pr_state for a done run that owes a visit, with pr_merged for a base, and with claim_stop for a stopped row. It joins the reads here.
# A project that wants another policy copies this file into its workflow folder and loads it with load("//queue.star", "queue").

load("@beehest//claims.star", "claim_stop")

# The severities in the order of the queue, most severe first. A severity that is not in the list sorts last.
SEVERITIES = ["P0", "P1", "P2", "P3", "P4"]

# The step and the code of the stop of a run that began on an item that was held. The engine records the stop, and the hold is read again from the tracker and the labels of the pass.
HELD_STEP = "queue"
HELD_CODE = 9

# The prefix of the step of a stop that claim_stop records, and the codes of its five causes. The queue calls claim_stop for such a stop, and any other stop stays.
CLAIM_STEP = "claim_stop:"
CLAIM_CODES = [8, 9, 10, 11, 13]

# The first code of a cause that needs the logins of the owner: claim_stop cannot judge it without them.
LOGIN_CODE = 10

# The code of an item that another person holds: the code of an assigned item of claim_stop.
ASSIGNED_CODE = 11

def _idle(held):
    return "hold" if held else "ready"

def _foreign(value):
    """The number of the reviewed pull request when a run recorded a foreign review, else 0. A foreign review has the reason foreign, a pull request number and open findings.
    The keys match whatever their case, as the record of a run decodes."""
    if type(value) != "dict":
        return 0
    folded = {k.lower(): v for k, v in value.items()}
    if folded.get("reason") != "foreign" or type(folded.get("pr")) != "int":
        return 0
    if type(folded.get("findings")) != "list" or len(folded["findings"]) == 0:
        return 0
    return folded["pr"]

def _stream_of(value):
    """The name of the stream that a run recorded in its value, or "" when the value has none. The key matches whatever its case, as the record of a run decodes."""
    if type(value) != "dict":
        return ""
    stream = {k.lower(): v for k, v in value.items()}.get("stream", "")
    return stream if type(stream) == "string" else ""

def _again(run, item, held, name, hold, own):
    """The state of a stopped row when its stop is read again, with the reason and the code of the stop that stands.
    The stop of a run that began on a held item is clear when no hold is set now. The stop of a claim_stop step with one of the codes 8, 9, 10, 11 and 13 is read by claim_stop, which judges the cause.
    The codes 10, 11 and 13 need own logins, so without them the stop stays. A stop of any other step stays, and so does a stop that claim_stop still gives."""
    stays = struct(state = "stopped", reason = run["stop_reason"], code = run["stop_code"])
    step, code = run["stop_step"], run["stop_code"]
    if step == HELD_STEP and code == HELD_CODE:
        return stays if held else struct(state = "ready", reason = "", code = 0)
    if not step.startswith(CLAIM_STEP) or code not in CLAIM_CODES:
        return stays
    if code >= LOGIN_CODE and len([login for login in own.get("logins", []) if login != ""]) == 0:
        return stays
    again = claim_stop(name = "%s-stop-%s" % (name, item), id = item, hold = hold, own = own)
    if again.ok:
        return struct(state = _idle(held), reason = "", code = 0)
    return struct(state = "stopped", reason = again.reason, code = again.code)

def _settle(run, item, held, name, hold, own, delivered, stream):
    """The state of a row from the last run of its item. A run that succeeded is done, unless its foreign review is owed another visit, the run is of another stream than `stream`, or the item is held.
    A run is of another stream when its value names a stream that is not `stream`. Such a row is ready for the reader, which has not run it. A reader with no stream reads every run as its own.
    An item that a merged pull request delivered is delivered, unless it has an open run, or a done run that is not held. A stopped row is read again by _again."""
    state = run["state"]
    stopped = state == "stopped"
    step, reason, code = (run["stop_step"], run["stop_reason"], run["stop_code"]) if stopped else ("", "", 0)
    value = None
    if delivered != 0 and state in ["none", "failed", "stopped"]:
        return struct(state = "delivered", stop_step = "", stop_reason = "", stop_code = 0, value = None)
    if state == "done":
        owed = _foreign(run["value"])
        if owed != 0 and pr_state(pr = owed, name = "%s-state-%s" % (name, run["item"])).state == "MERGED":
            state = _idle(held)
        elif held:
            # A held item is not done: a landing that the round rejected puts the item on hold, and the next pass must not offer it again.
            state = "hold"
        elif stream != "" and _stream_of(run["value"]) not in ["", stream]:
            state = "ready"
        else:
            value = run["value"]
    elif stopped:
        again = _again(run, item, held, name, hold, own)
        state, reason, code = again.state, again.reason, again.code
        if stream != "" and step == HELD_STEP and code == HELD_CODE:
            # A stream reader reads an item held when its run began as hold: the item is on hold now, and a handed item that the owner holds stays out of the ready rows.
            state, reason, code = "hold", "", 0
        if state != "stopped":
            step = ""
    elif state not in ["running", "failed"]:
        state = _idle(held)
    return struct(state = state, stop_step = step, stop_reason = reason, stop_code = code, value = value)

def _held_by_another(settled, run, pr, held_by, own):
    """The row of an item that another person holds: hold, with the code of an assigned item and the other people, when the row is ready, has no open pull request and its last run is not done.
    Any other row stays. held_by is the assignees that are not the account of the tracker, and the logins of own are taken out of it.
    A name of Beads can hold a comma, so an own login that is the whole of held_by is taken out before the split."""
    if settled.state != "ready" or run["state"] == "done" or pr != 0:
        return settled
    mine = [login.lower() for login in own.get("logins", [])]
    if held_by.lower() in mine:
        return settled
    others = [who for who in held_by.split(",") if who != "" and who.lower() not in mine]
    if len(others) == 0:
        return settled
    return struct(state = "hold", stop_step = "", stop_reason = "assigned to " + ",".join(others), stop_code = ASSIGNED_CODE, value = None)

def _delivered(base, name):
    """The number of the first pull request merged into base that closes each issue, by the reference "#N". A call with no base reads nothing and delivers nothing.
    This function is the one judge of the base: a pull request whose base field is another branch delivers nothing, whatever the forge listed."""
    found = {}
    if base == "":
        return found
    for pull in pr_merged(base = base, name = name + "-merged").pulls:
        if pull["base"] != base:
            continue
        for ref in pull["closing"]:
            if ref not in found or pull["number"] < found[ref]:
                found[ref] = pull["number"]
    return found

def _joined(pulls, hold):
    """What the open pull requests of each branch say about the item of that branch. Of many pull requests on one branch one from this repository counts before one from another, then the lowest number counts. One with the hold label holds the item."""
    joined = {}
    for p in pulls:
        one = joined.get(p["branch"], struct(number = 0, author = "", changes_requested = False, held = False, elsewhere = False))
        number, author, changes_requested, elsewhere = one.number, one.author, one.changes_requested, one.elsewhere

        # A recorded pr_list of an older build has no cross_repository: its rows join by the lowest number alone.
        other = p.get("cross_repository", False)
        if number == 0 or (other, p["number"]) < (elsewhere, number):
            number, author, changes_requested, elsewhere = p["number"], p["author"], p["review_decision"] == "CHANGES_REQUESTED", other
        held = one.held or (hold != "" and hold in p["labels"])
        joined[p["branch"]] = struct(number = number, author = author, changes_requested = changes_requested, held = held, elsewhere = elsewhere)
    return joined

def queue(name, hold = "", label = "", base = "", own = {}, stream = ""):
    """Reads the open items, the open pull requests and the last run of each item. Returns rows, free and pulls.
    A `stream` other than "" names the stream of the reader: a done row whose last run value names another stream is ready, not done, and has no value. A held row stays hold, and so does a row whose run stopped at the start on a hold that still stands. The default reads every run as its own.
    A `label` other than "" keeps only the rows of the items that carry that tracker label. A `base` other than "" keeps only the pull requests on that base in `pulls`.
    A `base` other than "" also reads the pull requests merged into it: a row whose issue one of them closes by a closing keyword has the state delivered and the field delivered, the number of that pull request, else 0.
    A delivered row replaces a ready, hold, failed or stopped row. It does not replace a running row, a done row, or a row whose foreign review is owed another visit.
    A stopped row has the field stop_code. A stop of a claim_stop step with one of the codes 8, 9, 10, 11 and 13 is read again on each pass by claim_stop, and so is the stop of an item that was held when its run began.
    The row is ready, or hold, when the new read is clear. The codes 10, 11 and 13 are read again only when `own` is {"logins": [...]}, the same dict that claim_stop takes. Any other stop stays.
    A pull request that names an open item by its branch holds that item when it carries the `hold` label, whatever its base.
    A row that would be ready, with no open pull request and no done last run, is hold when another person holds its item. It has the stop_code 11 and the stop_reason "assigned to <names>".
    Another person is an assignee that is not the account of the tracker and not one of the logins of `own`. A name of Beads that holds a comma counts as one login.
    The reads are recorded steps named <name>-items, <name>-pulls, <name>-runs and <name>-state-<item>, so a replay returns the first answers.
    A label adds the read <name>-all and a base adds the read <name>-all-pulls: the rows join with every open item and every open pull request.
    A running row has waiting True while its item waits for a person, and gave_place True while it also gave its place in the items queue back (agents.max_waiting).
    The rows are sorted by severity and then by item id. free is the cap of the items queue less its open runs, read before the runs."""
    items = item_list(label = label, name = name + "-items").items

    # A pull request names an open item whatever the label of that item, so the label does not narrow this read.
    named = items if label == "" else item_list(name = name + "-all").items
    listed_pulls = pr_list(base = base, name = name + "-pulls").pulls

    # A hold label on a pull request holds its item whatever the base of that pull request, so the base does not narrow the join.
    pulls = listed_pulls if base == "" else pr_list(name = name + "-all-pulls").pulls
    read = run_read(items = [i["id"] for i in items], name = name + "-runs")
    joined = _joined(pulls, hold)
    delivered = _delivered(base, name)
    rows = []
    for item, run in zip(items, read.runs):
        pull = joined.get(item["id"], struct(number = 0, author = "", changes_requested = False, held = False))
        number = delivered.get("#" + item["id"], 0)
        settled = _settle(run, item["id"], item["hold"] or pull.held, name, hold, own, number, stream)
        # A recorded item_list of an older build has no held_by.
        settled = _held_by_another(settled, run, pull.number, item.get("held_by", ""), own)
        rows.append(struct(
            item = item["id"],
            state = settled.state,
            severity = item["severity"],
            pr = pull.number,
            parent = item["parent"],
            author = pull.author,
            changes_requested = pull.changes_requested,
            labels = list(item["labels"]),
            stop_step = settled.stop_step,
            stop_reason = settled.stop_reason,
            stop_code = settled.stop_code,
            delivered = number if settled.state == "delivered" else 0,
            value = settled.value,
            # A recorded run_read of an older build has neither field.
            waiting = run.get("waiting", False),
            gave_place = run.get("gave_place", False),
        ))
    ids = [i["id"] for i in named]
    # The branch name of a foreign pull request is text that another account chose. It stays only when it is the id of an open item.
    listed = [struct(
        number = p["number"],
        branch = p["branch"] if not p["foreign"] or p["branch"] in ids else "",
        base = p["base"],
        author = p["author"],
        draft = p["draft"],
        title = p["title"],
        foreign = p["foreign"],
        item = p["branch"] if p["branch"] in ids else "",
    ) for p in listed_pulls]
    return struct(rows = sorted(rows, key = lambda r: (r.severity, r.item)), free = read.free, pulls = listed)

def _severity(row):
    if row.severity in SEVERITIES:
        return SEVERITIES.index(row.severity)

    return len(SEVERITIES)

def _group(row, me):
    # The work of others is a pull request whose author is not `me`. A review request does not decide it. It stays first whatever its review state is, so a pull request of another author with requested changes is here and not in group 1.
    if row.pr > 0 and row.author != "" and row.author != me:
        return 0

    if row.changes_requested:
        return 1

    if row.pr > 0:
        return 2

    return 3

def rank(rows, me):
    """Returns the ready rows in the order of work: first the pull requests of other authors than `me` (the work of others, whatever their review state),
    then our pull requests with requested changes, then our other work in flight (an open pull request), then the new rows.
    Inside each group, the rows of a container come before the loose rows, then the rows go by severity, then by item id. A row that is not ready is not offered.
    Two rows with the same keys keep the order of their item ids, so the input order does not change the result."""
    ready = [r for r in rows if r.state == "ready"]
    return sorted(ready, key = lambda r: (_group(r, me), 0 if r.parent != "" else 1, _severity(r), r.item))
