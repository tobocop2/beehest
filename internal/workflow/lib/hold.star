# The hold of an item that needs the owner: a question, the options and a recommendation, on the item and with the status hold.
# The helper waits for an answer. A run that holds an item does not end: it waits with the options of the note as choices, and the answer lifts the hold.
# A held run keeps its lane until a person answers.

# The most times that one lane may hold an item and be answered, before the run refuses. VOID_ASKS in review_fix.star is a different bound: it counts the owner questions about a void gate.
HOLD_ASKS = 3

def _text(value, what):
    """The trimmed text of a field of the note. A field that is not text, or that is blank, is refused with the name of the field."""
    if type(value) != "string" or value.strip() == "":
        fail("REFUSE: the hold note has no %s. Write the question, at least two options and a recommendation, each as non-blank text." % what)
    return value.strip()

def _decode(raw):
    """The note as a dict. Text that is not JSON, and JSON that is not an object, are refused with the start of the text."""
    decoded = json.decode(raw, default = ("invalid",))
    if type(decoded) != "dict":
        points = list(raw.codepoints())
        shown = raw if len(points) <= 200 else "".join(points[:200]) + "..."
        fail("REFUSE: the hold note is not a JSON object: %r. Write an object with the keys question, options and recommendation." % shown)
    return decoded

def _options(note):
    """The list of options of the note: at least two, each non-blank text, no text twice."""
    options = note.get("options")
    if type(options) != "list" or len(options) < 2:
        fail("REFUSE: the hold note has fewer than two options. A hold with one option asks the owner nothing.")
    texts = [_text(option, "option %d" % (n + 1)) for n, option in enumerate(options)]
    for n, text in enumerate(texts):
        if text in texts[:n]:
            fail("REFUSE: the hold note repeats option %d as option %d. Write options that differ." % (texts.index(text) + 1, n + 1))
    return texts

def asked_people(people, id):
    """The keywords of a wait that only `people` can answer, each with a comment on the issue `id`. One answer is enough. An empty list gives no keyword, so the wait takes an answer with no name."""
    return {"to": people, "via": int(id)} if people else {}

def hold_item(name, id, raw, forbid_text = [], shown = "", people = []):
    """Puts the item on hold with the note that an agent wrote, waits for an answer, and returns a struct with note (the text of the note), answer (the option that a person chose) and by (who chose it).

    by holds the names whose answer the forge proved, joined with commas. It is empty when the record names nobody, and then a caller must not say who answered.
    people lists the logins that may answer, each with a comment on the issue id. It is empty for a wait that takes an answer from `beehest answer`, which records no name.

    raw is the JSON text of one object with the keys question, options (a list of at least two different texts) and recommendation. A note that lacks one of them is refused
    with an error that names the field, and then the call writes no comment and no status. A good note is written with item_comment under the key hold-note.
    The call then waits with the options as choices, and an answer that is no option is refused. The wait sets the status hold when it is open and takes an answer, so status shows the question and the choices as soon as the item reads hold. After the answer it sets the status open, so the next guard read does not stop the run.
    name makes the step names of the call unique. forbid_text is passed to item_comment.
    shown is the text of the comment when it is not empty: the note is still checked, but the comment holds `shown` and not the note. The call still returns the text of the note.
    """
    note = _decode(raw)
    question = _text(note.get("question"), "question")
    options = _options(note)
    recommendation = _text(note.get("recommendation"), "recommendation")

    lines = ["Needs the owner: " + question, "", "Options:"]
    lines += ["%d. %s" % (n + 1, option) for n, option in enumerate(options)]
    lines += ["", "Recommendation: " + recommendation]
    text = "\n".join(lines)

    item_comment(name = name + "-note", id = id, key = "hold-note", text = shown if shown != "" else text, forbid_text = forbid_text)
    ruling = wait(text, name = name + "-answer", choices = options, holds = id, **asked_people(people, id))
    item_status(name = name + "-open", id = id, status = "open")
    return struct(note = text, answer = ruling.answer, by = ", ".join(sorted(ruling.verified or {})))
