# The hold of an item that needs the owner: a question, the options and a recommendation, on the item and with the status hold.
# The helper waits for an answer. A run that holds an item does not end: it waits with the options of the note as choices, and the answer lifts the hold.
# A held run keeps its lane until a person answers.

# The most times that one lane may hold an item and be answered, before the run refuses. VOID_ASKS in review_fix.star is a different bound: it counts the owner questions about a void gate.
HOLD_ASKS = 3

def _blank(value):
    return type(value) != "string" or value.strip() == ""

def _no_field(what):
    return "the hold note has no %s. Write the question, at least two options and a recommendation, each as non-blank text." % what

def _options_problem(options):
    """Why the list of options is wrong: it needs at least two, each non-blank text, no text twice. An empty text for a good list."""
    if type(options) != "list" or len(options) < 2:
        return "the hold note has fewer than two options. A hold with one option asks the owner nothing."
    for n, option in enumerate(options):
        if _blank(option):
            return _no_field("option %d" % (n + 1))
    texts = [option.strip() for option in options]
    for n, text in enumerate(texts):
        if text in texts[:n]:
            return "the hold note repeats option %d as option %d. Write options that differ." % (texts.index(text) + 1, n + 1)
    return ""

def _note_problem(raw):
    """Why the text is no note: it must be one JSON object with a question, options and a recommendation. An empty text for a good note."""
    note = json.decode(raw, default = ("invalid",))
    if type(note) != "dict":
        points = list(raw.codepoints())
        shown = raw if len(points) <= 200 else "".join(points[:200]) + "..."
        return "the hold note is not a JSON object: %r. Write an object with the keys question, options and recommendation." % shown
    if _blank(note.get("question")):
        return _no_field("question")
    problem = _options_problem(note.get("options"))
    if problem:
        return problem
    return _no_field("recommendation") if _blank(note.get("recommendation")) else ""

def hold_check(result):
    """The output_check of an agent step that may write a hold note in its output hold. Returns why hold_item would refuse the note, or an empty text for a good note and for no note.
    With this check the step corrects a wrong note in its own session."""
    if result.hold == "":
        return ""

    problem = _note_problem(result.hold)
    return "REFUSE: " + problem if problem else ""

def asked_people(people, id):
    """The keywords of a wait that only `people` can answer, each with a comment on the issue `id`. One answer is enough. An empty list gives no keyword, so the wait takes an answer with no name."""
    return {"to": people, "via": int(id)} if people else {}

def hold_item(name, id, raw, forbid_text = [], shown = "", people = [], key = "hold-note"):
    """Puts the item on hold with the note that an agent wrote, waits for an answer, and returns a struct with note (the text of the note), answer (the option that a person chose) and by (who chose it).

    by holds the names whose answer the forge proved, joined with commas. It is empty when the record names nobody, and then a caller must not say who answered.
    people lists the logins that may answer, each with a comment on the issue id. It is empty for a wait that takes an answer from `beehest answer`, which records no name.

    raw is the JSON text of one object with the keys question, options (a list of at least two different texts) and recommendation. A note that lacks one of them is refused
    with an error that names the field, and then the call writes no comment and no status. A good note is written with item_comment under key. A run writes one comment for each key, so a caller that asks more than once gives each question its own key.
    The call then waits with the options as choices, and an answer that is no option is refused. The wait sets the status hold when it is open and takes an answer, so status shows the question and the choices as soon as the item reads hold. After the answer it sets the status open, so the next guard read does not stop the run.
    name makes the step names of the call unique. forbid_text is passed to item_comment.
    shown is the text of the comment when it is not empty: the note is still checked, but the comment holds `shown` and not the note. The call still returns the text of the note.
    With no people, the comment ends with the command that answers with the number of an option.
    """
    problem = _note_problem(raw)
    if problem:
        fail("REFUSE: " + problem)

    note = json.decode(raw)
    question = note["question"].strip()
    options = [option.strip() for option in note["options"]]
    recommendation = note["recommendation"].strip()

    lines = ["Needs the owner: " + question, "", "Options:"]
    lines += ["%d. %s" % (n + 1, option) for n, option in enumerate(options)]
    lines += ["", "Recommendation: " + recommendation]
    text = "\n".join(lines)

    # A wait that asks people takes its answer from their comment, so only a wait with no people names the command.
    how = "" if people else "\n\nTo answer, run: beehest answer %s <number of the option>" % id
    item_comment(name = name + "-note", id = id, key = key, text = (shown if shown != "" else text) + how, forbid_text = forbid_text)
    ruling = wait(text, name = name + "-answer", choices = options, holds = id, **asked_people(people, id))
    item_status(name = name + "-open", id = id, status = "open")
    return struct(note = text, answer = ruling.answer, by = ", ".join(sorted(ruling.verified or {})))

# The answers about a fix with no commit that every caller gives. The first answer of the question, a run of the same check again, is the text of the caller.
ANSWER_AGENT = "answer the agent"
STOP_RUN = "stop the run"

# The comment on the item. It holds no text of the agent and no step name, so nothing private reaches the tracker.
UNMOVED_COMMENT = "The fix agent made no commit, so nothing changed since the last check. The run waits for an answer. beehest status shows the question and the numbered choices."

# The most characters of the report of the agent that the question shows: the last ones.
UNMOVED_REPORT = 2000

def _failed_steps(check, head):
    """The sentence that names the failed steps of a gate at the head with their exit codes. It is empty with no gate, and with a gate that passed, that read another commit or that gave no verdict."""
    if check == None or check.passed or check.head != head:
        return ""

    names = ["%s (exit code %d)" % (step["name"], step["rc"]) for step in check.steps if step["status"] == "fail"]
    if names:
        return " The gate failed at this commit: %s." % ", ".join(names)

    return "" if any([step["status"] == "unknown" for step in check.steps]) else " The gate failed at this commit and named no failed step."

def hold_unmoved(name, id, fix, check, again):
    """Holds the item because the agent step `fix` made no commit, so the same check of the same commit gives the same result. Waits for an answer and returns a struct with stop and text.

    check is the last gate of the item, or None. The question names the commit, the failed steps of check and the end of the report of the agent.
    again is the first answer, which runs the check again, such as "run the gate again". It gives an empty text and stop = False.
    The answer ANSWER_AGENT opens a second question. text holds its answer, and the caller starts another fix with it.
    The answer STOP_RUN gives stop = True and leaves the item on hold. The caller ends the run.
    name makes the step names of the call unique."""
    points = list((getattr(fix, "report", "") or fix.text).codepoints())
    report = "".join(points[-UNMOVED_REPORT:]).strip() or "nothing"
    question = "The fix agent made no commit, so the commit %s did not change.%s The report of the agent:\n%s" % (fix.head_sha, _failed_steps(check, fix.head_sha), report)
    note = {
        "question": question,
        "options": [again, ANSWER_AGENT, STOP_RUN],
        "recommendation": "Answer the agent when its report asks for something. Choose \"%s\" only when the cause was outside the commit." % again,
    }
    held = hold_item(name = name, id = id, raw = json.encode(note), shown = UNMOVED_COMMENT)

    if held.answer == STOP_RUN:
        item_status(name = name + "-stop", id = id, status = "hold")
        return struct(stop = True, text = "")

    if held.answer != ANSWER_AGENT:
        return struct(stop = False, text = "")

    told = wait("Write the answer for the fix agent. It gets the text in front of the findings.", name = name + "-text", schema = {"type": "string", "pattern": "\\S"}, holds = id)
    item_status(name = name + "-text-open", id = id, status = "open")
    return struct(stop = False, text = "The owner answered your last report, which came with no commit:\n" + told.answer)
