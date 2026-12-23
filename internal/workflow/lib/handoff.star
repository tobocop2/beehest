# The hand-off of an agent step that stops at its context cap: a note step writes what is done and what is owed, and a fresh step starts from the note.
# A project that wants another policy copies this file into its workflow folder and loads it with load("//handoff.star", "handoff_agent").

load("@beehest//hold.star", "hold_item")

# The most percent of the window that a cap may name. The note step runs in the session of the capped step and needs the rest of the window.
HANDOFF_CAP = 85

# The most replacements of one step, and of all steps of one item. A step may run once more than its limit, and a stop of a session that the call resumed is on top of both.
HANDOFF_STEP_LIMIT = 2
HANDOFF_ITEM_LIMIT = 3

# The most characters of a note that reach the replacement, and of the last words of the capped step in a fallback note.
HANDOFF_NOTE_SIZE = 2400
HANDOFF_TAIL_SIZE = 1500

# The prompt of the note step. The note step says the note as its last message and declares no output, so a step that writes no file gets the fallback note.
HANDOFF_PROMPT = "prompts/handoff.md"

# The keywords of the call that the note step keeps. Every other keyword of the call (skill, allow_paths, pin, env, max_turns and the rest) stays with the work step. It resumes the session of the capped step, so it runs on the same model, runner and sandbox.
NOTE_KEYS = ["model", "runner", "sandbox", "timeout", "idle_timeout"]

def _cut(text, size):
    """The text, or its first characters and "..." when it is longer than size. The result has at most size characters."""
    points = list(text.codepoints())
    if len(points) <= size:
        return text
    return "".join(points[:size - 3]) + "..."

def _tail(text, size):
    """The last size characters of the text."""
    points = list(text.codepoints())
    if len(points) <= size:
        return text
    return "".join(points[-size:])

def _started(name, percent, call, handoff, fresh):
    """Starts the agent step name with the cap and the note in its inputs. A fresh start drops the resume of the call."""
    args = dict(call)
    if fresh:
        args.pop("resume", None)
    inputs = dict(args.pop("inputs", {}))
    inputs["handoff"] = handoff
    return agent(name = name, max_context_percent = percent, inputs = inputs, **args)

def _fallback(step, note):
    """The note that the workflow builds from facts when the note step wrote none: why, the stop, the commit and the last words of the capped step."""
    why = "The note step timed out before it wrote a hand-off" if note.stop == "timeout" else "The note step wrote no hand-off"
    return "%s, so this note holds the facts of the capped step.\nThe step stopped at the %s cap.\nThe commit of the item folder is %s.\nThe last words of the step:\n%s" % (why, step.stop, step.head_sha, _tail(step.text, HANDOFF_TAIL_SIZE))

def _note(step, name, count, limit, percent, call):
    """Runs the note step in the session of the capped step and returns the note for the replacement, with a line that says which hand-off it is.

    The note step asks for a timeout as a result (timeout_as_stop), so a note step that times out has the stop "timeout" and gets the fallback note, which says that it timed out.
    """
    kept = {key: call[key] for key in NOTE_KEYS if key in call}
    note = agent(
        name = "%s-note-%d" % (name, count),
        prompt = HANDOFF_PROMPT,
        resume = step.session,
        edits = False,
        at = call.get("at", ""),
        timeout_as_stop = True,
        inputs = {"count": count, "limit": limit},
        **kept
    )
    text = _fallback(step, note) if note.stop != "" or note.text.strip() == "" else note.text.strip()
    return "Hand-off %d of %d: the capped step stopped at %d percent of the window.\n\n%s" % (count, limit, percent, _cut(text, HANDOFF_NOTE_SIZE))

def _held(item, left, name, why):
    """Puts the item on hold with the three ways on, and records on left that the item is held. The note holds no text of an agent."""
    note = {
        "question": "The %s step stopped at the context cap and %s. The item is not done." % (name, why),
        "options": [
            "Split the item into smaller items, so that each one fits in the context window.",
            "Raise the window with the setting agents.context_window_tokens, if the model has a larger one.",
            "Finish the item by hand in its folder.",
        ],
        "recommendation": "Split the item: a fresh session of this step filled its window, so the step has more work than one lane can hold.",
    }
    left["held"] = hold_item(name = name + "-hold", id = item.id, raw = json.encode(note), people = left.get("people", []))

def _free_stop(step, left, limit, call):
    """Says whether the stop of the first run uses no replacement: the call resumed a session, and that session can be full before the step does its work.
    left counts these stops, because a run may use the name of a patch once. An open run that recorded what follows such a stop keeps the count that it had."""
    if limit <= 0 or step.stop != "context" or call.get("resume", "") == "":
        return False
    left["resumed"] = left.get("resumed", 0) + 1
    return patched("handoff-resumed-%d" % left["resumed"])

def handoff_agent(item, left, limit, name, **call):
    """Runs an agent step. A run that stops at the context cap is followed by a note step and a replacement step that starts from the note.

    left is one dict for the item, such as {"left": HANDOFF_ITEM_LIMIT}, which all calls of the item share. Its key people is optional: the logins that may answer the hold (see hold_item). limit is the most replacements of this step. name is the name of the step.
    A session that the call resumes can be full before the step starts. A stop of that first run gives a note step and a fresh session, and it counts for no limit. Only a fresh session that stops uses a replacement, so only a fresh session puts the item on hold.
    The cap is max_context_percent, from 1 to 85, and 85 when the call gives none. A cap that is 0 or above 85 is refused before an agent starts.
    The replacement is the same call with the input handoff, and it starts a fresh session. The input is empty on the first run.
    A stop that is not context is returned as it is, and the caller handles it. When the last run still stops at the cap, or the item has no replacement left, the item goes on hold,
    the call waits until a person answers, left["held"] holds the result of hold_item (the note, the answer and who gave it), and the step is returned with its stop. A limit of 0 runs the step once and holds nothing.
    """
    percent = call.pop("max_context_percent", HANDOFF_CAP)
    if type(percent) != "int" or percent < 1 or percent > HANDOFF_CAP:
        fail("REFUSE: the cap of the %s step is %r. A step that may hand off needs a cap from 1 to %d percent, so that the note step has room in the window. Set a cap of %d or less." % (name, percent, HANDOFF_CAP, HANDOFF_CAP))

    step = _started(name, percent, call, "", False)
    free = 1 if _free_stop(step, left, limit, call) else 0
    limit += free
    for count in range(1, limit + 1):
        if step.stop != "context":
            return step
        if count > free:
            if left["left"] <= 0:
                _held(item, left, name, "the item has no hand-off left")
                return step
            left["left"] -= 1
        handoff = _note(step, name, count, limit, percent, call)
        step = _started("%s-%d" % (name, count), percent, call, handoff, True)

    if limit > 0 and step.stop == "context":
        _held(item, left, name, "each of its %d hand-offs did the same" % limit)
    return step
