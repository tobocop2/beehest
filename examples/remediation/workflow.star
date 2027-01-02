# The remediation workflow: plan, implement, then review and fix until the gate passes and the review approves.
# Every method value is in this file, in the review loop it loads, or in a prompt next to it. Go holds none of it.

load("@beehest//batch.star", "batch_merge")
load("@beehest//claims.star", "claim_stop")
load("@beehest//gate.star", "is_host_void")
load("@beehest//guards.star", "capped", "kept_history", "restart_steps", "stopped_before")
load("@beehest//handoff.star", "HANDOFF_CAP", "HANDOFF_ITEM_LIMIT", "HANDOFF_STEP_LIMIT", "handoff_agent")
load("@beehest//hold.star", "HOLD_ASKS", "asked_people", "hold_check", "hold_item")
load("@beehest//pull.star", "pull_checks", "tag_pull")
load("@beehest//queue.star", "SEVERITIES", "queue", "rank")
load("@beehest//survival.star", "merge_survival")
load("@beehest//threads.star", "resolve_answered")
load("//review_fix.star", "DESIGN_AFTER", "FIX_ESCALATE_AFTER", "HOST_LOSS_LIMIT", "VOID_ASKS", "VOID_RERUNS", "candidates_spent", "review_fix")
load("//scope.star", "fix_scope", "hold_scope")

# The model of each step of the method. This table is the one place a model is named. A project overrides the model or the runner of a step with vars.round.steps.
# fix runs the fix rounds up to vars.round.escalate_after, and fix_late runs the rounds after them.
STEP_DEFAULTS = {
    "plan": "opus",
    "implement": "sonnet",
    "review": "opus",
    "fix": "sonnet",
    "fix_late": "opus",
    "design": "opus",
    "take_review": "opus",
    "sync_review": "opus",
    "sync_resolve": "opus",
    "queue_audit": "sonnet",
    "settle": "sonnet",
}

# The family of a step that sets no model and no runner: the Claude Code tiers. The product keeps no table from a model name to a family, so a step that sets a model or a runner names its family.
DEFAULT_FAMILY = "claude"

# The reason that stands for the waiver of a pair of steps that both name no family, when the project states no waiver: the default steps are Claude Code tiers.
DEFAULT_WAIVER = "Claude Code tiers: one family by design"

# The steps that run on the implementer lane. A review step of the family of one of them is refused.
IMPLEMENTER_STEPS = ["implement", "fix", "fix_late"]

# The steps that review_fix takes. The other steps of STEP_DEFAULTS are agent calls of this file.
LOOP_STEPS = ["implement", "review", "fix", "fix_late", "design"]

# A pull request is stale after this many hours with no push, comment, review or answer from the author. The same values are the idle threshold and the grace period that the take-over passes to the step pr_take.
IDLE_HOURS = "1"
GRACE_HOURS = "1"

# The attribution patterns, each case-insensitive. No line of a pull request body, a commit message, an issue, a comment or a pull request title may match them.
# The last pattern is the ban on "Phase N" in text: a text names a change by its problem, fix and result, not by a phase of a plan.
# The merge adds the pattern of the tracker id of each item (id_patterns); the posting steps use only this list, because their text names the item.
ATTRIBUTION = ["(?i)noreply@anthropic", "(?i)laude-Session", "(?i)uthored-By: Claude", "(?i)Generated with \\[Claude", "(?i)\\bphase [0-9]+\\b"]

# The owner's answers to an item that asks for a feature for one domain. The last one keeps the item on hold.
DOMAIN_REFUSED = "Do not build it: keep the item on hold"
DOMAIN_OPTIONS = ["Build it so that it serves any domain", "Build it for this domain, as the item asks", DOMAIN_REFUSED]

# The outputs of a lane that hold the title and the text of the draft pull request.
DRAFT_OUTPUTS = ["pr_title", "pr_text"]

# The output that holds the question of a lane for the owner. A lane that asks stops there, so it may leave out every other output.
HOLD_OUTPUT = "hold"

# The outputs of the plan step beside the counts: its question for the owner and the acceptance script of the item.
PLAN_OUTPUTS = [HOLD_OUTPUT, "acceptance_script"]

# What a public text says about a draft whose last edit failed. It holds no words of the cause.
DRAFT_EDIT_FAILED = "The last edit of the title and the text of the pull request failed, so they can be words that no lane of this run wrote."

# The question about an item that changed after its answer quotes at most this many removed and this many added lines, each cut at this many characters.
CHANGED_LINES = 6
CHANGED_LINE_LIMIT = 160

# The most characters of the comments of the owner that the data file of a lane step holds.
COMMENT_LIMIT = 20000

# The characters that can stand before the words of a title: the marks of a heading, a list, a quote, a table, code and bold text, and the number of a section.
TITLE_MARKS = " #*_>|-+=`~[]().:0123456789"

# The five headings of the follow-up issue of a pull request that merged under an open review. Each finding of the review has the field `class`, the text of one heading after "## ". The body of the issue holds the count under each heading.
FOLLOWUP_HEADINGS = ["## fix not proven", "## claimed clause not pinned", "## dead code", "## wrong output", "## unpinned sibling"]

# The shape of the output `findings` of the foreign review. The engine checks the output against it and runs the step again on a value that does not fit. The class is the text of a heading of FOLLOWUP_HEADINGS after "## ".
FINDINGS_SCHEMA = {
    "type": "array",
    "items": {
        "type": "object",
        "required": ["id", "severity", "path", "text", "class"],
        "properties": {
            "id": {"type": "string"},
            "severity": {"enum": ["P0", "P1", "P2", "P3"]},
            "path": {"type": "string"},
            "text": {"type": "string"},
            "class": {"enum": [heading[3:] for heading in FOLLOWUP_HEADINGS]},
        },
    },
}

# The closing keywords of GitHub, as one pattern for a line of text: a keyword, an optional colon and an issue as #N, owner/repo#N or an issue URL. A pull request into a branch other than the trunk may not close an issue.
CLOSING_KEYWORDS = ["(?i)\\b(close|closes|closed|fix|fixes|fixed|resolve|resolves|resolved):?\\s+(([a-z0-9_.-]+/[a-z0-9_.-]+)?#[0-9]+|https?://github\\.com/[a-z0-9_.-]+/[a-z0-9_.-]+/issues/[0-9]+)"]

# The closing keywords with an issue of a named repository, as owner/repo#N or an issue URL. The closing line of the run is always a bare #N, so a text that holds the line may hold none of these off the trunk.
NAMED_CLOSING_KEYWORDS = ["(?i)\\b(close|closes|closed|fix|fixes|fixed|resolve|resolves|resolved):?\\s+([a-z0-9_.-]+/[a-z0-9_.-]+#[0-9]+|https?://github\\.com/[a-z0-9_.-]+/[a-z0-9_.-]+/issues/[0-9]+)"]

# The output of the full review that says whether the change fixes the whole item, and the value that says so. Each other value means a part.
FIXES_OUTPUT = "fixes"
FIXES_FULL = "full"

# The words of the closing line of a pull request: a full fix, a part, and the word of an older copy of this workflow off the trunk.
LINE_WORDS = ["Closes", "Refs", "Addresses"]

# The severities of a finding that a review writes. prompts/review.md names them.
FINDING_SEVERITIES = ["blocking", "deferred", "pre-existing", "minor"]

# A line of the mutation output is a finding only when it starts with this text. The log of the tool prints other lines, such as the line of a killed mutant that gremlins writes as KILLED TYPE at file:line:col.
FINDING_PREFIX = "finding: "

# The result lines that the mutation command prints. docs/design/workflow-files.md, "The mutation step of examples/remediation/", states the contract.
# A log is whole when its last such line is the end marker, the number printed in the marker equals the number of lived lines, and a result line comes before the marker.
MUTATION_PREFIX = "mutation-pr: "
MUTATION_END = "mutation-pr: end "
MUTATION_LIVED = "mutation-pr: lived "
MUTATION_COUNTS = "mutation-pr: applied="
MUTATION_RESULTS = ["mutation-pr: not applicable", "mutation-pr: no candidate"]

# The result line of a run that ended before it judged the change, such as a run that passed its time limit. The text after it says why.
MUTATION_NO_VERDICT = "mutation-pr: no verdict: "

# A number in a result line is made of the ten ASCII digits and is at most this long. The limit keeps every number inside the range of a 32-bit count.
MUTATION_DIGITS = "0123456789"
MUTATION_MAX_DIGITS = 9

def lane_scope(round_settings):
    """Returns the allow_paths setting of the lane, as a dict to pass with `**`.
    The setting vars.round.lane_kind names the kind of lane: impl (the default), papers or design. The settings function refuses any other kind, and a papers or design round with no allow_paths.
    An impl lane may change any path. A papers or design lane may change only the globs in vars.round.allow_paths.
    The implement step and every fix step fail, and the message names each path outside the globs, when they change another path."""
    if round_settings["lane_kind"] in ["papers", "design"]:
        return {"allow_paths": round_settings["allow_paths"]}

    return {}

# The settings of a round are the dict `round` of the project file vars: vars = {"round": {...}}. Each key has its type and the fix that a refusal names.
ROUND_KEYS = {
    "base": ("string", "the branch of the round, such as integration/r2"),
    "owner": ("string", "the login of the owner"),
    "lane_cap": ("int", "the number of lanes of the round that work at once, 1 or more: a pass starts at most this number less the open lanes. A lane that waits for an answer counts until it gives its place back (agents.max_waiting). An answered lane goes on at once, so the number can be above it until lanes end"),
    "fix_rounds": ("int", "the number of fix rounds for one item, 1 or more"),
    "label": ("string", "the tracker label that selects the items of the round"),
    "items": ("list", "the item ids of the round, in place of the label"),
    "next_base": ("string", "the branch of the next round, or an empty text for a round that does not cut"),
    "owner_email": ("string", "the email of the owner"),
    "approvers": ("list", "the logins of the people who approve the merge of work of the owner login, or an empty list to ask nobody. Each differs from the owner"),
    "integration_pr": ("int", "the number of the integration pull request, or 0 to let the round find it"),
    "merge": ("bool", "true to land approved items, false to land none"),
    "hand_off": ("bool", "true when the owner merges the approved pull requests: the round marks them ready and waits, and lands none itself"),
    "acceptance": ("string", "the acceptance script, or an empty text for none"),
    "union_gate": ("list", "the command that gates the union of a batch, a list of words, or an empty list for the gate of the project"),
    "base_result": ("string", "the file of the base result, or an empty text for none"),
    "ledger_dir": ("string", "the folder of the lane ledger, or an empty text for none. A folder turns on the admission check before the implement agent"),
    "base_reds": ("list", "the known base reds"),
    "base_reds_file": ("string", "the file of the known base reds"),
    "issue_headings": ("list", "the headings that the body of each filed issue holds, for example [\"## Problem\", \"## Solution\"], or an empty list for no check"),
    "hold_people": ("list", "the logins that may answer a hold of an item, each with a comment on its issue, or an empty list for an answer with no name"),
    "lane_kind": ("string", "impl, papers or design"),
    "allow_paths": ("list", "the paths that a papers or design lane may change"),
    "requeue_minutes": ("int", "the minutes after which the round reads the queue again while children run, 1 to 1440, or 0 to read it only when a child ends. Each timer pass runs the queue audit agent and the trunk sync"),
    "steps": ("dict", "a dict from a step name to {\"model\": text, \"runner\": text, \"family\": text, \"fallback\": dict}, for example {\"review\": {\"model\": \"your-model\", \"family\": \"your-family\"}}. A fallback is {\"model\": text, \"runner\": text, \"family\": text, \"free\": True}: the step runs on it when its usage window is spent"),
    "design_after": ("int", "the fixes on one mechanism before the design step, 1 to 100"),
    "void_reruns": ("int", "the reruns of a void gate, or of a mutation run with no verdict, before the loop asks the owner, 0 to 100"),
    "void_asks": ("int", "the questions to the owner about a void gate, or about a mutation run with no verdict, 0 to 100"),
    "escalate_after": ("int", "the last fix round that goes on in the session of the last lane, 0 to 100"),
    "handoff_percent": ("int", "the share of the context window, in percent, at which the implement, sweep and fix steps hand the item to a fresh agent, 1 to 85. The window is the setting agents.context_window_tokens"),
    "review_family_waiver": ("string", "the reason that the review step may run on the model family of the implement, fix or fix_late step, or an empty text for no waiver"),
    "agent_idle_minutes": ("int", "the minutes with no output after which an agent step ends and its item stops, 1 to 1440"),
    "streams": ("dict", "a dict from a stream name to {\"label\": text, ...}, for two or more streams that share the repository, or an empty dict for none"),
    "merge_stream": ("string", "the name of the one stream that lands the approved items, a key of vars.round.streams"),
}

# The keys that a stream block takes. Each key that the block leaves out takes the value of vars.round.
STREAM_KEYS = ["label", "items", "lane_cap", "fix_rounds", "requeue_minutes", "handoff_percent", "steps"]

# The most characters in a stream name.
STREAM_NAME_MOST = 32

# The default of agent_idle_minutes. A wait in one tool call writes no output, and the longest tool call of an agent in the records of a round was 26 minutes.
AGENT_IDLE_MINUTES = 60

# The keys that a round cannot go without, and the value of each other key that the file leaves out.
ROUND_REQUIRED = ["base", "owner", "lane_cap", "fix_rounds"]
ROUND_DEFAULTS = {
    "label": "",
    "items": [],
    "next_base": "",
    "owner_email": "",
    "approvers": [],
    "integration_pr": 0,
    "merge": False,
    "hand_off": False,
    "acceptance": "",
    "union_gate": [],
    "base_result": "",
    "ledger_dir": "",
    "base_reds": [],
    "base_reds_file": "",
    "issue_headings": [],
    "hold_people": [],
    "lane_kind": "impl",
    "allow_paths": [],
    "requeue_minutes": 10,
    "steps": {},
    "design_after": DESIGN_AFTER,
    "void_reruns": VOID_RERUNS,
    "void_asks": VOID_ASKS,
    "escalate_after": FIX_ESCALATE_AFTER,
    "handoff_percent": 80,
    "agent_idle_minutes": AGENT_IDLE_MINUTES,
    "review_family_waiver": "",
    "streams": {},
    "merge_stream": "",
}

# The most that a limit takes.
LIMIT_MOST = 100

# The most that agent_idle_minutes takes: one day.
AGENT_IDLE_MOST = 1440

# The most that requeue_minutes takes: one day.
REQUEUE_MOST = 1440

# The time that one write of a record file and one run of the acceptance script may take.
WRITE_TIMEOUT = "1m"
ACCEPTANCE_TIMEOUT = "30m"
APPROVAL_TIMEOUT = "24h"
THREADS_TIMEOUT = "24h"

# The survival comment of a landing shows this many rows, and a subject of a merge shows this many characters. The comment says how many rows it leaves out.
SURVIVAL_ROWS = 40
SURVIVAL_SUBJECT = 72

ALNUM = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

def _made_of(text, allowed):
    for c in text.elems():
        if c not in allowed:
            return False

    return True

def _valid_base(text):
    # A branch name that can be part of a round id: segments of letters, digits, "_", "." and "-" joined by "/". Each segment starts with a letter or a digit.
    if ".." in text:
        return False

    for segment in text.split("/"):
        if segment == "" or segment[0] not in ALNUM or not _made_of(segment[1:], ALNUM + "_.-"):
            return False

    return True

def _valid_item(text):
    # An item id is a number, or a beads id such as bd-12.
    if text != "" and _made_of(text, "0123456789"):
        return True

    prefix, found, rest = text.partition("-")
    return found != "" and prefix != "" and prefix[0] in ALNUM and _made_of(prefix, ALNUM + "_") and rest != "" and _made_of(rest, ALNUM + "_.-")

def _round_refuse(key, why):
    fail("REFUSE: vars.round.%s %s" % (key, why))

def _round_value(block, key, at = ""):
    # `at` is the path of the block that holds the key, such as "streams.build.", or empty for vars.round.
    kind, fix = ROUND_KEYS[key]
    if key not in block:
        return ROUND_DEFAULTS[key]

    value = block[key]
    if type(value) != kind:
        _round_refuse(at + key, "is %r, of type %s. Write %s." % (value, type(value), fix))

    return value

def _round_lists(got):
    for key in ["base_reds", "allow_paths", "issue_headings", "hold_people", "approvers"]:
        for entry in got[key]:
            if type(entry) != "string" or entry.strip() == "":
                _round_refuse(key, "lists a blank string. Write the entry or remove it.")

def _round_numbers(got, at = ""):
    for key, least in [("lane_cap", 1), ("fix_rounds", 1), ("integration_pr", 0)]:
        if got[key] < least:
            _round_refuse(at + key, "is %d. Write %s." % (got[key], ROUND_KEYS[key][1]))

    if got["requeue_minutes"] < 0 or got["requeue_minutes"] > REQUEUE_MOST:
        _round_refuse(at + "requeue_minutes", "is %d. Write %s." % (got["requeue_minutes"], ROUND_KEYS["requeue_minutes"][1]))

    for key, least in [("design_after", 1), ("void_reruns", 0), ("void_asks", 0), ("escalate_after", 0)]:
        if got[key] < least or got[key] > LIMIT_MOST:
            _round_refuse(at + key, "is %d. Write %s." % (got[key], ROUND_KEYS[key][1]))

    if got["agent_idle_minutes"] < 1 or got["agent_idle_minutes"] > AGENT_IDLE_MOST:
        _round_refuse(at + "agent_idle_minutes", "is %d. Write %s." % (got["agent_idle_minutes"], ROUND_KEYS["agent_idle_minutes"][1]))

    if got["handoff_percent"] < 1 or got["handoff_percent"] > HANDOFF_CAP:
        _round_refuse(at + "handoff_percent", "is %d. Write %s." % (got["handoff_percent"], ROUND_KEYS["handoff_percent"][1]))

def _step_entry(name, entry, at = ""):
    # One entry of vars.round.steps: a dict of a model (non-blank text), a runner (text) and a family (non-blank text). Returns the entry with the default model of the step.
    # A step that sets a model or a runner names its family. A step that sets neither is of the default family.
    path = at + "steps." + name
    if type(entry) != "dict":
        _round_refuse(path, "is %r, of type %s. Write a dict with a model, a runner, a family or all of them, for example {\"model\": \"your-model\", \"family\": \"your-family\"}." % (entry, type(entry)))

    for field in entry:
        if field not in ["model", "runner", "family", "fallback"]:
            _round_refuse(path + "." + field, "is not a step field. The fields are: model, runner, family, fallback.")

    model = entry.get("model", STEP_DEFAULTS[name])
    if type(model) != "string" or model.strip() == "":
        _round_refuse(path + ".model", "is %r. Write the name of a model, or leave the key out for the default." % (model,))

    runner = entry.get("runner", "")
    if type(runner) != "string":
        _round_refuse(path + ".runner", "is %r, of type %s. Write the name of a runner, or an empty text for the pool." % (runner, type(runner)))

    family = entry.get("family", DEFAULT_FAMILY)
    if "family" not in entry and ("model" in entry or "runner" in entry):
        _round_refuse(path + ".family", "is missing. A step that sets a model or a runner names the family of its model, for example {\"family\": \"your-family\"}.")

    if type(family) != "string" or family.strip() == "":
        _round_refuse(path + ".family", "is %r. Write the name of the model family, or leave the key out for the default." % (family,))

    # Families compare after trimming and case folding, so the entry keeps the folded text.
    got = {"model": model, "runner": runner, "family": family.strip().lower()}
    if "fallback" in entry:
        got["fallback"] = _fallback_entry(path + ".fallback", entry["fallback"], runner)

    return got

def _fallback_entry(path, entry, runner):
    # The free fallback of a step: a dict of a model, a runner and a family (non-blank text) and free, which must be True. A fallback has no fallback of its own.
    # Its runner is a named runner other than the runner of the step: the pool picks a runner of one agent only.
    if type(entry) != "dict":
        _round_refuse(path, "is %r, of type %s. Write a dict with a model, a runner, a family and free, for example {\"model\": \"free-model\", \"runner\": \"your-runner\", \"family\": \"your-family\", \"free\": True}." % (entry, type(entry)))

    for field in entry:
        if field not in ["model", "runner", "family", "free"]:
            _round_refuse(path + "." + field, "is not a fallback field. The fields are: model, runner, family, free.")

    for field in ["model", "runner", "family", "free"]:
        if field not in entry:
            _round_refuse(path + "." + field, "is missing. A fallback names its model, runner, family and free.")

    for field in ["model", "runner", "family"]:
        if type(entry[field]) != "string" or entry[field].strip() == "":
            _round_refuse(path + "." + field, "is %r. Write non-blank text." % (entry[field],))

    if entry["free"] != True:
        _round_refuse(path + ".free", "is %r. A paid fallback is not allowed: write True for a model that costs nothing, or leave the fallback out." % (entry["free"],))

    if entry["runner"] == runner:
        _round_refuse(path + ".runner", "is %r, the same runner as the step. Name another runner for the fallback." % (runner,))

    return {"model": entry["model"], "runner": entry["runner"], "family": entry["family"].strip().lower(), "free": True}

def _round_steps(block, at = ""):
    # Returns every step of STEP_DEFAULTS with its model, runner and family. A step that the project leaves out keeps its default model, the pool and the default family.
    for name in block:
        if name not in STEP_DEFAULTS:
            _round_refuse(at + "steps." + name, "is not a step. The steps are: %s." % ", ".join(sorted(STEP_DEFAULTS)))

    return {name: _step_entry(name, block[name], at) if name in block else {"model": STEP_DEFAULTS[name], "runner": "", "family": DEFAULT_FAMILY} for name in STEP_DEFAULTS}

def _families(step):
    # The families of a step: its own, and the family of its fallback when it names one.
    if "fallback" in step:
        return [step["family"], step["fallback"]["family"]]

    return [step["family"]]

def _meeting_keys(step, other):
    # The family keys of step whose family the other step has too: "family", "fallback.family", both, or none when the sets do not meet.
    theirs = _families(other)
    keys = ["family"] if step["family"] in theirs else []
    if "fallback" in step and step["fallback"]["family"] in theirs:
        keys.append("fallback.family")

    return keys

def _remedy(prefix, keys):
    # The words of a refusal for the keys to change together: one key, or "both" and two keys.
    if len(keys) == 1:
        return prefix + keys[0]

    return "both %s and %s" % (prefix + keys[0], prefix + keys[1])

def _names_family(step):
    # True when the project wrote a family for the step: its own, or one in a fallback.
    return "family" in step or "fallback" in step

def _review_family(steps, given, waiver, stated, at = "", against = None):
    # A review on the family of an implementer step judges its own work with the same blind spots, so it is refused unless the waiver holds a reason.
    # `given` is the steps dict of the project. `stated` is true when the project writes a waiver that is not blank: a blank waiver is no waiver.
    # Two steps that both name no family are the default tiers, so a project that states no waiver gets the default waiver for that pair.
    # A pair in which a step names its family needs the waiver of the project. Returns true when a pair passed on the waiver.
    # `at` is the path of the stream that holds the review step, or empty. `against` is None for the steps of the same block, or (steps, given, at, name) of a stream that hands its work to this one.
    other_steps, other_given, other_at, of = (steps, given, at, "") if against == None else (against[0], against[1], against[2], " of the stream " + against[3])
    # A step that names a fallback is of two families, its own and the family of its fallback: the sets of the review step and of an implementer step must not meet.
    used = False
    for other in IMPLEMENTER_STEPS:
        keys = _meeting_keys(steps["review"], other_steps[other])
        if not keys:
            continue

        reason = waiver
        if not stated and not _names_family(given.get("review", {})) and not _names_family(other_given.get(other, {})):
            reason = DEFAULT_WAIVER

        if reason.strip() == "":
            family = steps["review"]["family"] if keys[0] == "family" else steps["review"]["fallback"]["family"]
            whose = "family" if family == other_steps[other]["family"] else "family of the fallback"
            # Each way out names every key of one side that meets, so that the change of those keys ends the refusal of this pair.
            own = _remedy("vars.round.%ssteps.review." % at, keys)
            theirs = _remedy("vars.round.%ssteps.%s." % (other_at, other), _meeting_keys(other_steps[other], steps["review"]))
            _round_refuse(at + "steps.review." + keys[0], "is %r, the %s of the %s step%s. Review on another family: set %s or %s, or state the reason in vars.round.review_family_waiver." % (family, whose, other, of, own, theirs))

        used = True

    return used

def _idle(round_settings):
    """The idle_timeout of each agent step: vars.round.agent_idle_minutes as a duration text."""
    return "%dm" % round_settings["agent_idle_minutes"]

def _model(round_settings, name):
    return round_settings["steps"][name]["model"]

def _runner(round_settings, name):
    return round_settings["steps"][name]["runner"]

def _fallback(round_settings, name):
    # The fallback keyword of an agent call: the model, the runner and the word free of the fallback of the step, or None for a step with none. The family is a settings key only.
    got = round_settings["steps"][name].get("fallback")
    if got == None:
        return None

    return {"model": got["model"], "runner": got["runner"], "free": got["free"]}

def _round_lane(got):
    if got["lane_kind"] not in ["impl", "papers", "design"]:
        _round_refuse("lane_kind", "is %r. Write impl, papers or design." % got["lane_kind"])

    if got["lane_kind"] != "impl" and len(got["allow_paths"]) == 0:
        _round_refuse("lane_kind", "is %r and vars.round.allow_paths is empty. List the paths that the lane may change." % got["lane_kind"])

def _round_selector(block, got):
    has_label = "label" in block
    has_items = len(got["items"]) > 0
    if has_label and has_items:
        fail("REFUSE: a round takes one item selector: set vars.round.label or vars.round.items, not both.")

    if not has_label and not has_items:
        fail("REFUSE: a round needs an item selector: set vars.round.label or vars.round.items.")

    if has_label and got["label"].strip() == "":
        _round_refuse("label", "is blank. Write the tracker label that selects the items.")

    for item in got["items"]:
        if type(item) != "string" or not _valid_item(item):
            _round_refuse("items", "lists %r. Write an item id: a number, or a beads id such as bd-12." % item)

def _valid_stream(name):
    # A stream name: letters, digits, "_" and "-", the first a letter or a digit, at most STREAM_NAME_MOST characters.
    return name != "" and len(name) <= STREAM_NAME_MOST and name[0] in ALNUM and _made_of(name[1:], ALNUM + "_-")

def _stream_block(name, block, got, given):
    # Returns the settings of the stream `name` and its steps as the project gives them: the shared values of `got` with each key of the stream block. The `steps` of the block replace the entry of each step that they name.
    at = "streams." + name + "."
    if type(block) != "dict":
        _round_refuse("streams." + name, "is %r, of type %s. Write a dict of stream settings, for example {\"label\": \"land\"}." % (block, type(block)))

    for key in block:
        if key not in STREAM_KEYS:
            _round_refuse(at + key, "is not a stream setting. The stream settings are: %s." % ", ".join(STREAM_KEYS))

    if "label" in block and "items" in block:
        _round_refuse(at + "items", "is set with a label. A stream takes one item selector: write its label or its items, not both.")

    if "label" not in block and "items" not in block:
        _round_refuse(at + "label", "is missing. Add the tracker label that selects the items of the stream, or write its items.")

    out = dict(got)
    for key in block:
        out[key] = _round_value(block, key, at)

    if "label" in block and out["label"].strip() == "":
        _round_refuse(at + "label", "is blank. Write the tracker label that selects the items of the stream.")

    for item in out["items"]:
        if type(item) != "string" or not _valid_item(item):
            _round_refuse(at + "items", "lists %r. Write an item id: a number, or a beads id such as bd-12." % item)

    _round_numbers(out, at)
    merged = dict(given)
    merged.update(block.get("steps", {}))
    out["steps"] = _round_steps(merged, at)

    return out, merged

def _round_streams(block, got, given, stated):
    # Checks vars.round.streams and vars.round.merge_stream. Returns the settings of each stream, by name, with `merge` true for the merging stream only, and whether a review passed on the waiver.
    streams = got["streams"]
    for key in ["merge", "label", "items"]:
        if key in block:
            why = "is not allowed with streams. Write vars.round.merge_stream, the name of the stream that lands the approved items." if key == "merge" else "is not allowed with streams. Write it in each stream."
            _round_refuse(key, why)

    resolved = {}
    given_of = {}
    labels = {}
    taken = {}
    used = False
    for name in streams:
        at = "streams." + name + "."
        if not _valid_stream(name):
            _round_refuse("streams." + name, "is not a stream name. Write letters, digits, `_` and `-`, the first a letter or a digit, at most %d characters." % STREAM_NAME_MOST)

        resolved[name], given_of[name] = _stream_block(name, streams[name], got, given)
        # Labels compare after trimming and case folding, as the forge reads them.
        label = resolved[name]["label"].strip().lower()
        if label != "" and label in labels:
            _round_refuse("streams." + labels[label] + ".label", "is %r, the label of the stream %s. Each stream has its own label." % (resolved[name]["label"], name))

        labels[label] = name
        for item in resolved[name]["items"]:
            if item in taken:
                _round_refuse("streams." + taken[item] + ".items", "lists %r, an item of the stream %s. Each item belongs to one stream." % (item, name))

            taken[item] = name

        if _review_family(resolved[name]["steps"], given_of[name], got["review_family_waiver"], stated, at):
            used = True

    merger = got["merge_stream"]
    if merger.strip() == "":
        _round_refuse("merge_stream", "is missing. Add it: %s." % ROUND_KEYS["merge_stream"][1])

    if merger not in streams:
        _round_refuse("merge_stream", "is %r, which is not a stream. The streams are: %s." % (merger, ", ".join(streams)))

    for name in streams:
        resolved[name]["merge"] = name == merger
        if name != merger and _review_family(resolved[merger]["steps"], given_of[merger], got["review_family_waiver"], stated, "streams." + merger + ".", (resolved[name]["steps"], given_of[name], "streams." + name + ".", name)):
            used = True

    return resolved, used

def _stream_refuse(stream, streams):
    if stream == "":
        fail("REFUSE: vars.round.streams is set and no stream is named. Put the label of one stream on the item, or add the item to the items of a stream. The streams are: %s." % ", ".join(streams))

    fail("REFUSE: stream %r is not in vars.round.streams. The streams are: %s." % (stream, ", ".join(streams) or "none"))

def settings(project, stream = ""):
    """Returns the settings of the round as a dict, with the default of each key that the project vars leave out.
    With vars.round.streams set, `stream` names the stream whose settings it returns: the shared values with the keys of the stream block, and `merge` true for the stream that vars.round.merge_stream names only. With no streams, `stream` is empty.
    The engine reads no setting. This function is the one check of them: it refuses project vars with no `round`, a missing key, a key of the wrong type, a value out of range and a key that is no setting,
    and it refuses a method setting of the vars (the lists, the dicts, the gate map and the changelog) of the wrong type or form, each with a message that names the key and the fix. `project` is the value of facts(). Every entry of the file is a round or a child of one, so every entry reads them."""
    if "round" not in project.vars:
        fail("REFUSE: the project vars hold no round. Add the settings of the round to the project file: vars = {\"round\": {\"base\": \"integration/r2\", \"owner\": \"your-login\", \"lane_cap\": 4, \"fix_rounds\": 5, \"label\": \"beehest-round\"}}.")

    block = project.vars["round"]
    if type(block) != "dict":
        fail("REFUSE: vars.round is %r, of type %s. Write a dict of the round settings, for example {\"base\": \"integration/r2\"}." % (block, type(block)))

    for key in block:
        if key not in ROUND_KEYS:
            _round_refuse(key, "is not a round setting. The settings are: %s." % ", ".join(sorted(ROUND_KEYS)))

    for key in ROUND_REQUIRED:
        if key not in block:
            _round_refuse(key, "is missing. Add it: %s." % ROUND_KEYS[key][1])

    got = {key: _round_value(block, key) for key in ROUND_KEYS}

    for key in ["base", "owner"]:
        if got[key].strip() == "":
            _round_refuse(key, "is blank. Write %s." % ROUND_KEYS[key][1])

    if not _valid_base(got["base"]):
        _round_refuse("base", "is %r. Write a branch name such as integration/r2: letters, digits, `.`, `_` and `-`, with `/` between parts." % got["base"])

    if "base_reds_file" not in block:
        got["base_reds_file"] = "../base-reds-" + got["base"].replace("/", "_2F") + ".md"
    elif got["base_reds_file"].strip() == "":
        _round_refuse("base_reds_file", "is blank. Write the file of the known base reds, or leave the key out for ../base-reds-<base>.md, one file for each round.")
    elif _leaves_project(got["base_reds_file"]):
        _round_refuse("base_reds_file", "is %r, which leaves the folder of the project. Write a path from the folder of the round that stays in the project folder, such as ../base-reds.md, or an absolute path." % got["base_reds_file"])

    _round_numbers(got)
    given = got["steps"]
    got["steps"] = _round_steps(given)
    stated = got["review_family_waiver"].strip() != ""
    streams = got["streams"]
    resolved = {}
    if len(streams) == 0:
        if "merge_stream" in block:
            _round_refuse("merge_stream", "is set and vars.round.streams is not. Write the streams, or remove merge_stream.")

        if stream != "":
            _stream_refuse(stream, streams)

        used = _review_family(got["steps"], given, got["review_family_waiver"], stated)
    else:
        resolved, used = _round_streams(block, got, given, stated)
        if stream not in resolved:
            _stream_refuse(stream, streams)

        if project.tracker == "local":
            _round_refuse("streams", "is set, and the local tracker keeps no labels, so no stream can hand an item to the merging stream. Use a tracker with labels, or remove streams and merge_stream.")

    if stated and used:
        publish("review_family_waiver", got["review_family_waiver"], name = "review-family-waiver")

    _round_lists(got)
    _round_lane(got)
    if len(streams) == 0:
        _round_selector(block, got)

    _method_vars(project.vars)
    _public_branches(project.vars, got)
    if ci_once(project) and got["base"] == project.base_branch:
        _vars_refuse("ci_once", "is true, and the round lands on the trunk %s. A lane merge there needs the Actions runs that ci_once cancels. Set vars.round.base to an integration branch, or set vars.ci_once to false." % project.base_branch)

    if len(streams) == 0:
        return got

    return resolved[stream]

def _leaves_project(path):
    """Reports whether a relative path from the folder of the round leaves the folder of the project, its parent: its clean form starts with two ".." parts or more. An absolute path is the choice of the owner."""
    if path.startswith("/"):
        return False
    depth = 0
    for part in path.split("/"):
        if part == "..":
            depth -= 1
        elif part not in ["", "."]:
            depth += 1
        if depth < -1:
            return True
    return False

# The method settings of the project vars that the example and its prompts read. Each key is optional. The lists hold text, the dicts map text to text.
METHOD_LISTS = ["gate_files", "conventions", "brief_rules", "stacked_rules", "limits", "traps", "token_rules"]
METHOD_DICTS = ["people", "epics"]

def _vars_refuse(key, why):
    fail("REFUSE: vars.%s %s" % (key, why))

def _is_text(value):
    return type(value) == "string" and value.strip() != ""

def _method_vars(vars):
    """Refuses a method setting of the project vars that has the wrong type or a blank entry, before any step runs. The engine keeps vars a free map, so this function is the one check of these keys.
    The keys are the lists and dicts of facts, the gate map and the changelog path. A key that the project leaves out passes. Each refusal names the key and the fix."""
    for key in METHOD_LISTS:
        if key in vars:
            _method_list(key, vars[key])

    for key in METHOD_DICTS:
        if key in vars:
            _method_dict(key, vars[key])

    if "gate_map" in vars:
        _method_gate_map(vars["gate_map"])

    if "changelog" in vars:
        _method_changelog(vars["changelog"])

    if "clean_command" in vars:
        _method_words("clean_command", vars["clean_command"])

    if "ci_wait" in vars:
        _method_ci_wait(vars["ci_wait"])

    if "private_names" in vars:
        _method_private_names(vars["private_names"])

    if "ci_once" in vars:
        _method_ci_once(vars["ci_once"])

# The least characters of a private name. A shorter name matches almost every text, and scripts/name-scan.sh has the same limit.
NAME_LEAST = 4

# The keys of vars.round that name a branch that the round pushes.
PUBLIC_BRANCH_KEYS = ["base", "next_base"]

def _squashed(text):
    """Returns the text in lower case with no space and none of the signs that stand for a space in a branch name."""
    for sign in [" ", "-", "_", ".", "/"]:
        text = text.replace(sign, "")
    return text.lower()

def _method_private_names(value):
    # A refusal of this setting never prints the value, because the value is private.
    if type(value) != "list":
        _vars_refuse("private_names", "is of type %s. Write a list of names, for example [\"a customer\"], or leave the key out." % type(value))

    for n, name in enumerate(value):
        if type(name) != "string" or len(_squashed(name)) < NAME_LEAST or name != name.strip() or "\\" in name or "\n" in name:
            _vars_refuse("private_names", "holds a wrong entry %d. Write each name as text on one line, with no space at its ends, no backslash and %d characters or more. A space and the signs - _ . / do not count." % (n + 1, NAME_LEAST))

# Reads the private names on stdin, one line for each: the position of the entry, a space and the name. Its arguments select the commits.
# It prints the position and the commit of the first match, and never a name or a message, because the engine keeps the output of a command step.
# A git error exits with 3 and a missing list with 4, so an error never reads as no match. A line break in a message counts as a space.
MESSAGES_SCRIPT = r"""messages=$(git log --no-color --format='%x01%H%n%B' "$@") || exit 3
{ cat && printf '\001\n%s\n' "$messages"; } | LC_ALL=C awk '
function check(n) {
    for (n = 1; n <= count && !found; n++) if (index(text, names[n]) > 0) { print entry[n], commit; found = 1 }
}
$0 == "\001" && !reading { reading = 1; next }
!reading { count++; entry[count] = $1; $1 = ""; names[count] = tolower(substr($0, 2)); next }
substr($0, 1, 1) == "\001" { check(); commit = substr($0, 2); text = ""; next }
{ $1 = $1; text = text " " tolower($0) }
END { if (!reading || count == 0) exit 4; check() }
'"""

# What to do about a refused message in the folder of an item. The commit is not in the forge, so a new message rewrites nothing that is public.
REWORD = "Reword the commit in the folder of the item: `git commit --amend` for the last commit, `git rebase -i` for an earlier one."

def public_messages(project, item, step, head, since, advice = REWORD):
    """Stops the run before the push of `head` when the message of a commit that no ref of `since` holds has a name of vars.private_names. A project with no such name runs no step.
    A message is public after the push, and the engine pushes no rewritten commit. The refusal gives the position of the entry and the commit, and neither the name nor the message."""
    names = project.vars.get("private_names", [])
    if len(names) == 0:
        return

    # awk folds the case of the letters a to z only, so a name with other letters is also looked for in lower case and in upper case.
    lines = ["%d %s" % (n + 1, form) for n, name in enumerate(names) for form in [name, name.lower(), name.upper()]]
    read = command(name = "messages-" + step, run = ["sh", "-c", MESSAGES_SCRIPT, "messages", head, "--not"] + since + ["--"], stdin = "\n".join(lines) + "\n")
    if read.rc != 0:
        fail("REFUSE: the step messages-%s could not read the messages of the commits that %s does not hold, so nothing was pushed. Check the folder of the item. %s" % (step, " or ".join(since), restart_steps(item)))

    found = read.stdout.split()
    if len(found) > 0:
        fail("REFUSE: the message of the commit %s holds the entry %s of vars.private_names, so nothing was pushed. %s %s" % (found[1], found[0], advice, restart_steps(item)))

def _public_branches(vars, round_settings):
    """Refuses a round with a private name in a branch that it pushes: the branch is public after its first push. The refusal names the entry by its position.
    A branch name holds no space, so the check compares the two texts without spaces and without the signs that stand for one."""
    for key in PUBLIC_BRANCH_KEYS:
        for n, name in enumerate(vars.get("private_names", [])):
            if _squashed(name) in _squashed(round_settings[key]):
                _vars_refuse("private_names", "has the entry %d in the name of the branch vars.round.%s. Give the branch a neutral name before its first push." % (n + 1, key))

def _method_ci_once(value):
    if type(value) != "bool":
        _vars_refuse("ci_once", "is %r. Write true to run Actions once on the integration pull request, or false or leave the key out to run it on every lane branch." % (value,))

def ci_once(project):
    """Returns true when the project sets vars.ci_once. The engine then cancels the Actions runs of the lane branches, and ci_sweep runs Actions once on the integration branch after the gate."""
    return project.vars.get("ci_once") == True

def sweep_runs(name, branch, kind, tip = "", gate_green = False):
    """Sweeps the Actions runs of the branch, as the step <name>. A sweep that the forge failed breaks nothing, so it prints a line and the run goes on."""
    swept = ci_sweep(name = name, branch = branch, kind = kind, tip = tip, gate_green = gate_green)
    if swept.error != "":
        print("the CI sweep of %s did not finish: %s" % (branch, swept.error))
    return swept

def sweep_lane_runs(project, item, name):
    """Cancels the Actions runs of the lane branch of the item, as the step <name>, when the project sets vars.ci_once. The runs of the branch that a push started are not needed: Actions runs on the integration pull request."""
    if ci_once(project):
        sweep_runs(name, item.id, "lane")

def _method_ci_wait(value):
    if type(value) != "dict" or sorted(value.keys()) != ["every", "require", "rounds"]:
        _vars_refuse("ci_wait", "is %r. Write a dict with the three keys require, every and rounds, for example {\"require\": [\"build\"], \"every\": \"3m\", \"rounds\": 20}, or leave the key out for no CI wait." % (value,))

    names, every, reads = value["require"], value["every"], value["rounds"]
    if type(names) != "list" or [name for name in names if not _is_text(name)] != []:
        _vars_refuse("ci_wait", "has require %r. Write the names of the checks that CI must post as a list of text, or an empty list." % (names,))

    # sleep takes more forms than this, such as 1h30m. The check keeps one number and one unit, so a wrong text is refused before any agent starts.
    if type(every) != "string" or len(every) < 2 or every[-1] not in "smh" or not _made_of(every[:-1], "0123456789") or int(every[:-1]) < 1:
        _vars_refuse("ci_wait", "has every %r. Write the time between two reads as a whole number and a unit, such as \"90s\" or \"3m\"." % (every,))

    if type(reads) != "int" or reads < 1 or reads > LIMIT_MOST:
        _vars_refuse("ci_wait", "has rounds %r. Write the most reads as a whole number from 1 to %d." % (reads, LIMIT_MOST))

def _method_words(key, value):
    if type(value) != "list" or len(value) == 0 or [word for word in value if not _is_text(word)] != []:
        _vars_refuse(key, "is %r. Write the command as a list of words that are not blank, for example [\"sh\", \"/opt/clean-lane.sh\"], or leave the key out." % (value,))

def _method_list(key, value):
    if type(value) != "list":
        _vars_refuse(key, "is %r, of type %s. Write a list of text, for example [\"a fact\"]." % (value, type(value)))

    for entry in value:
        if not _is_text(entry):
            _vars_refuse(key, "lists %r. Write each fact as text that is not blank, or remove the item." % (entry,))

def _method_dict(key, value):
    if type(value) != "dict":
        _vars_refuse(key, "is %r, of type %s. Write a dict of text to text, for example {\"name\": \"value\"}." % (value, type(value)))

    for name, entry in value.items():
        if not _is_text(name) or not _is_text(entry):
            _vars_refuse(key, "holds a blank or non-text name or value (%r: %r). Write both as text or remove the entry." % (name, entry))

def _method_gate_map(value):
    if type(value) != "dict":
        _vars_refuse("gate_map", "is %r, of type %s. Write a dict of each CI command to a list of gate_steps names, for example {\"make test\": [\"test\"], \"go install x@v1\": []}." % (value, type(value)))

    for command_text, names in value.items():
        if not _is_text(command_text) or type(names) != "list":
            _vars_refuse("gate_map", "holds %r: %r. Write the CI command as text and the gate_steps names that run it as a list, or [] when it is not a check." % (command_text, names))

        for name in names:
            if not _is_text(name):
                _vars_refuse("gate_map", "lists %r for the command %r. Write each gate_steps name as text that is not blank." % (name, command_text))

def _method_changelog(value):
    # The check compares the path with the lines that git prints, so only the exact form of such a line matches.
    if not _is_text(value):
        _vars_refuse("changelog", "is %r. Write the path of the changelog, a relative path to a file of the repository, or leave the key out." % (value,))

    if value.startswith("/") or value.startswith("./") or value.endswith("/") or ".." in value.split("/"):
        _vars_refuse("changelog", "is %r. The changelog is a file of the repository, and the check compares it with the paths that git prints. Use a relative path to a file, with no `..`, no leading `/` or `./` and no trailing `/`." % (value,))

def regressions(value):
    """Returns the regression count that the output `regressions` of a report holds, or None when the count is unknown.
    The output is a text. Spaces around the number are allowed. A text that is not a whole number gives None: an unknown count is never a pass."""
    number = value.strip()
    return int(number) if number.isdigit() else None

def regression_rise(start, end):
    """Returns the reason to hold the item, and an empty text when the regression count did not rise from the output `regressions` of the plan (`start`) to the one of the full review that is checked (`end`). The loop checks after each full review.
    Both counts are the regressions open at the head of the report, so they compare like with like: a defect that an earlier round found and a later round fixed is in neither.
    A count that is unknown in either output holds the item: the prompts ask both lanes for a whole number."""
    before = regressions(start)
    after = regressions(end)
    if before == None:
        return "The report of the plan has no regression count that can be read. An unknown count blocks the item: a person reads the reports and rules."

    if after == None:
        return "The report of the review has no regression count that can be read. An unknown count blocks the item: a person reads the reports and rules."

    if after <= before:
        return ""

    return "The regression count rose from %d to %d between the plan and a review. A rise blocks the item: a person reads the reports and rules." % (before, after)

def mutation_command(project):
    """Returns the mutation command of the project: the list of words in the key mutation_command of its vars. The key is required, and the run is refused before any agent starts when it is missing or is not a list of words.
    The command runs on the build host in the slot class mutation. The workflow adds one word at the end, the base ref (origin/ and vars.round.base), so the command mutates only the lines that differ from it."""
    words = project.vars.get("mutation_command")
    if type(words) != "list" or len(words) == 0 or [w for w in words if type(w) != "string" or w == ""] != []:
        fail("REFUSE: vars.mutation_command of the project file is %r. Set it to the command that runs the mutation tool, a list of words such as [\"sh\", \"scripts/mutation-pr.sh\"]. See docs/design/workflow-files.md, the mutation step" % (words,))

    return words

def require_review_skill_named(project):
    """Stops the run before any agent starts when the project vars do not name the review skill of the sweep step. The key vars.review_skill is required: the workflow names no skill itself."""
    name = project.vars.get("review_skill")
    if type(name) != "string" or name.strip() == "":
        fail("REFUSE: vars.review_skill of the project file is %r. Set it to the name of the skill that the sweep step loads after the implement step, such as \"your-review-skill\". See docs/design/workflow-files.md, the review skill of the sweep step" % (name,))

def require_runner_that_loads_skills(project, round_settings, step):
    """Stops the run before any agent starts when the step or its fallback is on a runner whose agent CLI has no line that loads a skill before the first turn, because the sweep step cannot start then.
    A step on the pool needs no check of its own runner: the sweep step itself refuses the runner that the pool picks. A runner that the facts do not list is left to the agent step, which refuses an unknown runner."""
    runner = _runner(round_settings, step)
    known = project.runners.get(runner) if runner != "" else None
    if known != None and not known["loads_skills"]:
        fail("REFUSE: runner %s of step %s has no line that loads a skill before the first turn, so the sweep step cannot start on it. The step did not start. Set vars.round.steps.%s.runner to a runner of an agent that has one, or to an empty text for the pool." % (runner, step, step))

    fallback = _fallback(round_settings, step)
    known = project.runners.get(fallback["runner"]) if fallback != None else None
    if known != None and not known["loads_skills"]:
        fail("REFUSE: the fallback runner %s of step %s has no line that loads a skill before the first turn, so the sweep step cannot start. The step did not start. Set vars.round.steps.%s.fallback.runner to a runner of an agent that has one, or remove the fallback." % (fallback["runner"], step, step))

def _number(word, key):
    """Returns the whole number in a word of the shape key=digits, or -1 for any other word. The digits are the ten ASCII digits, at most MUTATION_MAX_DIGITS of them, so int() never fails and no number passes that is too big to count."""
    prefix = key + "="
    if not word.startswith(prefix):
        return -1

    digits = word[len(prefix):]
    if len(digits) == 0 or len(digits) > MUTATION_MAX_DIGITS or [c for c in digits.elems() if c not in MUTATION_DIGITS] != []:
        return -1

    return int(digits)

def _is_counts(line):
    """Reports whether the line is a counts line: mutation-pr: applied=N killed=K lived=L timed_out=T."""
    words = line.split()
    keys = ["applied", "killed", "lived", "timed_out"]
    return line.startswith(MUTATION_COUNTS) and len(words) == 5 and [i for i in range(4) if _number(words[i + 1], keys[i]) < 0] == []

def _is_result(line):
    """Reports whether the line is a result line of the command: a counts line, "not applicable" or "no candidate"."""
    return _is_counts(line) or [r for r in MUTATION_RESULTS if line.startswith(r)] != []

def mutation_cut(lines):
    """Returns why the log of the mutation command is cut, or an empty text when it is whole. A log is whole when its last line that starts with "mutation-pr: " is the end marker (mutation-pr: end count=N printed=P),
    P equals the number of lines that start with "mutation-pr: lived ", and a result line comes before the marker. The reader never decides "not applicable" or "no candidate": the command does."""
    marks = [line for line in lines if line.startswith(MUTATION_PREFIX)]
    if len(marks) == 0:
        return "it printed no line that starts with \"mutation-pr: \", so it has no result line and no end marker"

    words = marks[-1].split()
    if not marks[-1].startswith(MUTATION_END) or len(words) != 4 or _number(words[2], "count") < 0 or _number(words[3], "printed") < 0:
        return "its last line that starts with \"mutation-pr: \" is not the end marker \"mutation-pr: end count=N printed=P\": " + marks[-1]

    lived = len([line for line in marks if line.startswith(MUTATION_LIVED)])
    printed = _number(words[3], "printed")
    if printed != lived:
        return "the end marker says printed=%d, but the log holds %d lines that start with \"mutation-pr: lived \", so lines are missing" % (printed, lived)

    if [line for line in marks[:-1] if _is_result(line)] == []:
        return "no result line (a counts line, \"not applicable\" or \"no candidate\") comes before the end marker"

    return ""

def mutation_lived(lines):
    """Returns the finding for a whole log that reports a lived mutant, or an empty text. The contract says that a lived mutant gives an exit code other than 0, so a log with a lived line, or with
    a counts line whose lived number is above 0, at exit code 0 is not trusted. Call it for a log that mutation_cut accepted."""
    marks = [line for line in lines if line.startswith(MUTATION_PREFIX)]
    lived_lines = len([line for line in marks if line.startswith(MUTATION_LIVED)])
    lived_counted = [n for n in [_number(line.split()[3], "lived") for line in marks if _is_counts(line)] if n > 0]
    if lived_lines == 0 and lived_counted == []:
        return ""

    return "The mutation command reported a lived mutant and exited with code 0. A lived mutant must give an exit code other than 0, so the log is not trusted. Read the lived mutants in the log, then add tests that kill them. If the command hides the exit code of the tool, fix the command."

def mutation_no_verdict(run):
    """Returns why the mutation run reached no verdict, or an empty text when it reached one. A run has no verdict when it exits with another code than 0, prints no finding, and its last line that starts with
    "mutation-pr: " is "mutation-pr: no verdict: <reason>". A finding wins: a mutant that lived is a fact about the change, also when the time ended before the other mutants ran."""
    lines = [line.strip() for line in run.stdout.split("\n")]
    marks = [line for line in lines if line.startswith(MUTATION_PREFIX)]
    if run.rc == 0 or marks == [] or not marks[-1].startswith(MUTATION_NO_VERDICT) or [line for line in lines if line.startswith(FINDING_PREFIX)] != []:
        return ""

    return marks[-1][len(MUTATION_NO_VERDICT):]

def run_mutation(words, base, head, again):
    """Runs the mutation command and returns its first run that has a verdict. A run with no verdict says nothing about the change, so no fix agent reads it.
    The command runs again again.reruns times at once. Then a person gets up to again.asks questions, and each answer runs the command again. Then the item stops.
    Each run is a new step, so a replay never reads an old run as the answer. An open run that recorded a fix after a run with no verdict keeps that path: again.seen counts such runs, so each has its own patch name."""
    command_line = words + ["origin/" + base]
    run = command(name = "mutation", run = command_line, host = "build", at = head, slots = "mutation")
    reason = mutation_no_verdict(run)
    if reason == "":
        return run

    again.seen["count"] += 1
    if not patched("mutation-no-verdict-%d" % again.seen["count"]):
        return run

    for attempt in range(1, again.reruns + again.asks + 1):
        if attempt > again.reruns:
            wait(
                "The mutation run reached no verdict for %s at %s in %d runs. The last run says: %s. Fix the cause, then answer to run it again." % (again.item, head, attempt, reason),
                name = "mutation-no-verdict-%d" % attempt,
                **asked_people(again.people, again.item)
            )

        run = command(name = "mutation-again-%d" % attempt, run = command_line, host = "build", at = head, slots = "mutation")
        reason = mutation_no_verdict(run)
        if reason == "":
            return run

    fail("REFUSE: the mutation run reached no verdict for %s at %s after %d reruns and %d questions. The last run says: %s" % (again.item, head, again.reruns, again.asks, reason))

def check_mutation(words, base, head, again):
    """Runs the mutation command of the project on the build host, in the slot class mutation, and returns the findings as text. An empty text means the head is clean.
    `base` is vars.round.base: the last word of the command is origin/<base>. `head` is the commit that the gate tested, and the command runs in a checkout or a clone at that commit.
    The command prints one finding per line, such as finding: path/file.go:12: a mutant lived: ARITHMETIC_BASE, and exits with a code other than 0 when the run fails.
    A run that applied no mutant is a failed run: the command says so itself. A diff that holds nothing to mutate exits with 0, as "not applicable" or "no candidate".
    Exit code 0 with a text on stderr means that the log of the host job could not be read: the finding says so and does not blame the command.
    Exit code 0 is a pass only when the log is whole (see mutation_cut) and reports no lived mutant (see mutation_lived). A cut log, or a log with no result line, gives one finding that names the missing end marker. A whole log with a lived mutant gives one finding that names the contract. A run that exits with another code than 0 is refused whether its log is whole or cut: its lines are the findings.
    The output of a failed host job is the end of its log, so it holds the noise of the tool too. A failed run gives each line that starts with "finding: " as one finding, without the prefix.
    A failed run with no such line gives one finding with its exit code and the end of its log, the last 20 non-blank lines at most. A failed run that printed no line gives one finding with its exit code.
    A run with no verdict gives no finding: run_mutation runs it again or asks a person, within the limits of `again`."""
    run = run_mutation(words, base, head, again)
    lines = [line.strip() for line in run.stdout.split("\n") if line.strip() != ""]
    if run.rc == 0 and run.stderr.strip() != "":
        return "The mutation run failed. Each line is one finding:\n- The log of the mutation job could not be read, so its result is not known: " + run.stderr.strip() + ". The command may be correct. Run it again. If the log stays unreadable, check the build host."

    if run.rc == 0:
        cut = mutation_cut(lines)
        if cut == "":
            lived = mutation_lived(lines)
            if lived == "":
                return ""

            return "The mutation run failed. Each line is one finding:\n- " + lived

        return "The mutation run failed. Each line is one finding:\n- The log of the mutation command is cut, so its result is not trusted: " + cut + ". The log must end with the end marker \"mutation-pr: end count=N printed=P\" after a result line. Fix the command so that it prints the result lines of its target, then run it again."

    found = [line[len(FINDING_PREFIX):] for line in lines if line.startswith(FINDING_PREFIX)]
    if found != []:
        return "The mutation run failed. Each line is one finding:\n" + "\n".join(["- " + line for line in found])

    cause = "The mutation command exited with code %d and printed no finding. A run that fails is a finding. Read its log, then fix the cause." % run.rc
    if lines == []:
        return cause

    return "The mutation run failed. This is one finding:\n- " + cause + " The end of the log:\n" + "\n".join(["  " + line for line in lines[-20:]])

def ci_failed(got):
    """Returns the finding for a read of the CI whose state is failure: one line for each failing check that is not a status of the engine, with its conclusion and link. A check fails when its bucket is not pass, pending or skipping, the same rule as the tally of the engine, so a bucket that the forge adds later is listed too."""
    rows = [row for row in got.checks if row.state not in ["pass", "pending", "skipping"] and not row.engine]
    return "CI failed on the head of the pull request. Each line is one failing check:\n" + "\n".join(["- %s (%s): %s" % (row.name, row.conclusion, row.link) for row in rows])

def only_canceled(got):
    """Says whether each failing check of a read of the CI is a canceled one. A canceled run that counts as failed, such as a job at its time limit, has the state fail and the conclusion of a canceled run."""
    return [row for row in got.checks if row.state not in ["pass", "pending", "skipping", "cancel"] and row.conclusion.lower() != "cancelled" and not row.engine] == []

def wait_for_ci(item, pr, wait, reran = False, head = ""):
    """Reads the CI of pull request `pr` until its state is not pending, at most wait["rounds"] reads, wait["every"] apart, and returns the findings as text.
    A success gives an empty text, and a failure gives the failing checks. A state that is still pending at the last read ends the run with a REFUSE that names the pending and the missing checks.
    The state is the one that pr_checks judges. The head of a candidate is pushed before its gate runs, so the CI runs during the gate and the wait after it is short.
    With `reran` a canceled run was just started again. The forge shows its new checks a short time later, so canceled checks alone are no failure until the last read.
    With `head`, only the checks of that commit count. The forge moves the head of a pull request a short time after its branch, so a read of another head is no result."""
    for n in range(wait["rounds"]):
        got = pull_checks(name = "ci", pr = pr, require = wait["require"])
        stale = head != "" and got.head != head
        if got.state == "success" and not stale:
            return ""

        if got.state == "failure" and not stale and not (reran and n + 1 < wait["rounds"] and only_canceled(got)):
            return ci_failed(got)

        if n + 1 == wait["rounds"]:
            if stale:
                fail("REFUSE: pull request %d still shows the head %s after %d %s, %s apart, and not the commit %s. %s" % (pr, got.head, wait["rounds"], "read" if wait["rounds"] == 1 else "reads", wait["every"], head, restart_steps(item)))

            pending = [row.name for row in got.checks if row.state == "pending" and not row.engine]
            fail("REFUSE: the CI of pull request %d is still pending after %d %s, %s apart.%s%s %s" % (pr, wait["rounds"], "read" if wait["rounds"] == 1 else "reads", wait["every"], " Pending: %s." % ", ".join(pending) if pending else "", " Missing: %s." % ", ".join(got.missing) if got.missing else "", restart_steps(item)))

        sleep(wait["every"], name = "ci-wait")

def wait_integration_ci(item, pr, wait, reran, head):
    """Waits for the CI of the integration pull request `pr` at the landed commit `head` as wait_for_ci does, and ends the run with a REFUSE that lists the failing checks when the CI failed."""
    found = wait_for_ci(item, pr, wait, reran = reran, head = head)
    if found != "":
        fail("REFUSE: the integration pull request %d has a red CI. %s\nThe batch has landed. Fix each failing check on the round branch by hand, then run the round again." % (pr, found))

def lane_hold(lane):
    """The note for the owner that a fix lane wrote in its output `hold`. An empty text means the lane asks nothing."""
    return lane.hold

def lane_report(lane):
    """Checks the report that a lane wrote, as the command step candidate-lane-report, and returns the findings as text. An empty text means the report is whole.
    `remedy report` reads the report from its stdin and judges it against the head of the lane: the four tables, the head, the line about background commands and, with the flag `--before-review`, the section `## Before review`.
    Exit code 2 means the check could not run, and it ends the item. Every other code except 0, such as 1, 3 or 127, is a defect of the lane: its output is the findings, and they send the lane back to a fix."""
    done = command(name = "candidate-lane-report", run = ["remedy", "report", "/dev/stdin", "--head", lane.head_sha, "--before-review"], stdin = lane.report, stop_on_rc = [2])
    if done.rc == 0:
        return ""

    return "The report of the lane has a defect. Each line is one finding:\n" + done.stdout.strip()

def admit_implement(item, plan, round_settings):
    """Runs `remedy admit impl` as the step admit-implement before the implement agent, when the round sets ledger_dir."""
    if round_settings["ledger_dir"] == "":
        return

    command(
        name = "admit-implement",
        run = ["remedy", "admit", "impl", "--lane", "implement", "--key", item.id, "--state", round_settings["ledger_dir"], "--mechanism", "implement", "--acceptance", round_settings["acceptance"], "--base-result", round_settings["base_result"]] + (["--new-behavior"] if plan.new_behavior != "no" else []),
        stop_on_rc = [1, 2],
    )

def issue_number(id):
    """Returns the number of the GitHub issue that an item id names, or 0 for an id that is not a plain issue number."""
    if id.isdigit() and int(id) > 0:
        return int(id)

    return 0

def parent_pull_state(parent):
    """Returns the state of the pull request on the branch of the parent: "OPEN", then "MERGED", else "". With "" the item passes no parent to pr_open. Only an open one stacks the item, and then its base is not the base of the round.
    A pull request that only names the parent is not the parent's. A parent with no pull request of its own, such as an epic, is no parent to stack on."""
    if parent.id == "":
        return ""

    states = [pull["state"] for pull in pr_history(name = "parent-history", item = parent.id).pulls if pull["branch"] == parent.id]
    for state in ["OPEN", "MERGED"]:
        if state in states:
            return state

    return ""

def closing_line(project, base, id, stacked):
    """Returns the closing line of the body of a pull request for the item `id`: Closes when the pull request goes into the trunk, Addresses for any other branch (the branch of an open parent included), so a pull request into a branch never closes an issue before the trunk gets it. An id that is no issue number gets no line."""
    number = issue_number(id)
    if number == 0:
        return ""

    return ("Closes" if base == project.base_branch and not stacked else "Addresses") + " #%d" % number

def issue_line(id, full):
    """Returns the closing line of the pull request of the item `id` on every base: Closes for a full fix, Refs for a part and for a change that no review judged yet. An id that is no issue number gets no line."""
    number = issue_number(id)
    if number == 0:
        return ""

    return ("Closes" if full else "Refs") + " #%d" % number

def with_closing_line(body, id, line):
    """Returns the body with `line` in the place of each line that is a closing line of the item `id`, or with the line after the body when it has none. Every other line stays."""
    own = ["%s #%d" % (word, issue_number(id)) for word in LINE_WORDS]
    rows = body.replace("\r\n", "\n").split("\n")
    if [row for row in rows if row in own] == []:
        return with_line(body.strip(), line)

    return "\n".join([line if row in own else row for row in rows])

def set_closing_line(project, base, id, full, words):
    """Writes the closing line of the review verdict into the pull request of the item: Closes for a full fix, else Refs. An id that is no issue number has no line. A line that the run wrote last and that is right already costs no edit.
    The edit names the body that the run wrote last. When the forge holds another one, the edit is refused with that body, and the run changes the closing line of that body only, so the words of a person stay.
    A failed edit is printed. The merge then refuses the pull request, because the closing line and the closes list of the member differ."""
    line = issue_line(id, full)
    if line == "" or (words != None and words["written"] != None and words["line"] == line):
        return

    expected = with_line(words["written"]["text"], words["line"]) if words != None and words["written"] != None else line
    rules = body_rules(project, base)
    edit = pr_edit(name = "closing-line", body = with_closing_line(expected, id, line), expect_body = expected, failure = "return", forbid_text = rules)
    if edit.error != "" and edit.number != 0:
        edit = pr_edit(name = "closing-line-kept", body = with_closing_line(edit.body, id, line), expect_body = edit.body, failure = "return", forbid_text = rules)

    if edit.error != "":
        print("the closing line of the draft was not written: " + edit.error)
    elif words != None:
        words["line"] = line

def with_line(text, line):
    """Returns the text with the line after it, one blank line between them. An empty line leaves the text as it is."""
    if line == "":
        return text

    return line if text == "" else text + "\n\n" + line

def closes_of(project, base, id, stacked):
    """Returns the issues that the pull request of the item `id` closes. It follows closing_line: the issue of the item when the body says Closes, and none otherwise."""
    number = issue_number(id)
    if number == 0 or base != project.base_branch or stacked:
        return []

    return [number]

def hand_to_owner(prs, base, repo, name, own, hold, forbid_text):
    """Marks the pull requests that pass the guards ready and waits until the owner merges them. The round calls it when the owner merges."""
    return hand_off(prs = prs, base = base, repo = repo, name = name, own = own, hold = hold, forbid_text = forbid_text)

def address_problem(owner_email):
    """Returns why the commits of this item would carry a wrong address, or "" when they carry the address of the owner. A round with no owner_email checks nothing.
    Git takes the address from the settings of the clone, so a clone of another account commits as that account."""
    if owner_email == "":
        return ""

    got = command(name = "commit-address", run = ["git", "config", "user.email"])
    address = got.stdout.strip()
    fix = "Run `git config user.email %s` in the clone, or correct vars.round.owner_email if it is the wrong value. Then run the item again." % owner_email
    if got.rc != 0:
        return "REFUSE: git has no commit address in the folder of the item, and vars.round.owner_email is %s. %s" % (owner_email, fix)

    # A dry run runs no command, so it reads no address. Case does not count, as in the guard of the merge.
    if address != "" and address.lower() != owner_email.lower():
        return "REFUSE: git commits as %s in the folder of the item, and vars.round.owner_email is %s. %s" % (address, owner_email, fix)

    return ""

def public_rules(project, base = ""):
    """Returns the forbid_text patterns of every public text: the attribution patterns, one pattern for each name of vars.private_names, and the closing keywords when `base` is a branch other than the trunk.
    A name is text and not a pattern, and its case does not count. A refusal gives the position of the pattern in this list, and never the name."""
    rules = ATTRIBUTION + ["(?i)\\Q%s\\E" % name for name in project.vars.get("private_names", [])]
    return rules if base in ["", project.base_branch] else rules + CLOSING_KEYWORDS

def body_rules(project, base):
    """Returns the forbid_text patterns of a text that holds the closing line of the run: the body of the pull request, and the texts that the merge reads.
    They are public_rules, except that off the trunk only a keyword with a named repository is forbidden. The line is a bare #N, and each other bare one is refused elsewhere: draft_problem and require_no_closing read the words, and the merge compares the issues that the pull request closes with the closes list of the member."""
    return public_rules(project) + ([] if base == project.base_branch else NAMED_CLOSING_KEYWORDS)

def require_no_closing(title, text):
    """Stops the run when the title or the text of a new pull request closes an issue with a keyword. Only the closing line of the run may close an issue."""
    refs = closing_references(text = title + "\n" + text)
    if refs:
        fail("REFUSE: the title or the text of the new pull request closes %s with a closing keyword, and only the closing line of the run may close an issue. Remove the keyword from the text of the item." % ", ".join(refs))

def count_problem(review, first):
    """What is wrong with the output regressions of a plan or a review, or an empty text. Only the first answer of a step is refused: a count that is still wrong holds the item (regression_rise), and does not end the run."""
    count = getattr(review, "regressions", None)
    if not first or count == None or regressions(count) != None:
        return ""

    return "The output `regressions` is not a whole number. Write the count of the open regressions as digits only, such as 0."

def review_problem(review, first):
    """What is wrong with the outputs of a review beyond the form of its findings, or an empty text: an empty text or an unknown severity of a finding, and a regression count that is no whole number."""
    for finding in json.decode(review.findings):
        if finding["text"].strip() == "":
            return "A finding has an empty text, so the fix gets nothing to do. Say in `text` what is wrong."

        if finding["severity"] not in FINDING_SEVERITIES:
            return "A finding has a severity that is not in the list. Use one of: %s." % ", ".join(FINDING_SEVERITIES)

    return count_problem(review, first)

def id_patterns(ids):
    """Returns the forbid_text patterns of a merge for the ids of its items, to add to the attribution patterns. No line of a pull request body or of a commit message may match them.
    A text names a change by its problem, fix and result, and never by a tracker id. An id that is only digits is the number of a GitHub issue, which a body may cite as #N, so it adds no pattern."""
    patterns = []
    for id in ids:
        if not id.isdigit():
            patterns.append("(?i)\\b" + id.replace(".", "\\.") + "\\b")

    return patterns

def severity_problem(severity, operator):
    """Returns why a filed issue may not have this severity, or an empty text. An issue carries one of P0 to P3. Severity is operator-first:
    an issue that an operator hits in normal use is never below P2, and any other issue is never above P2."""
    if severity not in SEVERITIES[:4]:
        return "severity %s is not one label of P0, P1, P2 or P3" % _shown(severity)

    rank = SEVERITIES.index(severity)
    if operator and rank > 2:
        return "an issue that an operator hits in normal use is never below P2, and this one is %s" % severity

    if not operator and rank < 2:
        return "an issue that an operator does not hit in normal use is never above P2, and this one is %s" % severity

    return ""

FINDING_FIELDS = ["id", "title", "body", "found", "severity", "operator"]

def changelog_missing(changelog, base, head, id, fetch = False):
    """Returns the reason to refuse a change, or "" when it may merge: the project declares a changelog and the change from the base to `head` does not touch that file.
    A project that declares none passes. The paths come from git in the folder of the item. Both merge paths call this, so the rule has one place.
    `fetch` is true for a head that may not be in the folder yet (the members of a batch): the head is fetched before it is read."""
    if changelog == "":
        return ""

    if fetch:
        got = command(name = "changelog-fetch-" + id, run = ["git", "fetch", "origin", head], stop_on_rc = [2])
        if got.rc != 0:
            return "REFUSE: the head %s of item %s could not be fetched, so the changelog %s could not be checked: %s" % (head, id, changelog, got.stderr.strip())

    # With -z git writes each path as it is. Without it, git writes a path with a letter outside ASCII between quotes and with escapes.
    paths = command(name = "changed-paths-" + id, run = ["git", "diff", "--name-only", "-z", "origin/" + base + "..." + head], stop_on_rc = [2])
    if paths.rc != 0:
        return "REFUSE: the changed paths of item %s could not be read, so the changelog %s could not be checked: %s" % (id, changelog, paths.stderr.strip())

    if changelog not in paths.stdout.split("\x00"):
        return "REFUSE: the project declares the changelog %s and this change does not touch it. Add the entry for the change to the file." % changelog

    return ""

def _shown(value):
    """The value as a refusal shows it, behind or inside a short reason."""
    return _cut(repr(value))

def _cut(text):
    """The text of an agent in a refusal, cut after 200 characters. The engine cuts a long refusal at its end, so a long text must not push the reason out."""
    points = list(text.codepoints())
    return text if len(points) <= 200 else "".join(points[:200]) + "..."

def _decode_problem(text, what, empty):
    """Why the JSON text of an agent output cannot be read, or an empty text."""
    if type(json.decode(text, default = ("invalid",))) != "tuple":
        return ""

    return "REFUSE: %s is not valid JSON: %r. Write %s when there is nothing to report" % (what, _cut(text), empty)

def decode_output(text, what, empty):
    """Decodes the JSON text of an agent output. `what` names the output in a refusal, and `empty` is the value to write when there is nothing to report. A text that is not JSON is refused with `what` and the first 200 characters of the text."""
    problem = _decode_problem(text, what, empty)
    if problem:
        fail(problem)

    return json.decode(text)

def _findings_form(findings, output, headings):
    """What is wrong with the list of an output that file_parked files, or an empty text. file_parked and the output_check of the step that writes the list both read it here."""
    if type(findings) != "list":
        return "REFUSE: the output %s is not a JSON list. Write [] when no finding stays open" % output

    seen = []
    for entry in findings:
        if type(entry) != "dict":
            return "REFUSE: an entry of %s is not a JSON object. The entry is %s" % (output, _shown(entry))

        for field in FINDING_FIELDS:
            if field not in entry:
                return "REFUSE: an entry of %s has no %r. The entry is %s" % (output, field, _shown(entry))

        id = entry["id"]
        if type(id) != "string" or id == "" or id != id.lower() or not id.replace("-", "").isalnum() or id in seen:
            return "REFUSE: an id of a finding in %s is empty, repeated or not words in lower case joined by hyphens. The id is %s" % (output, _shown(id))

        seen.append(id)

        for field in ["title", "body", "found"]:
            if type(entry[field]) != "string" or entry[field].strip() == "":
                return "REFUSE: the finding %s has an empty %s" % (_cut(id), field)

        lines = [line.strip() for line in entry["body"].split("\n")]
        for heading in headings:
            if heading.strip() not in lines:
                return "REFUSE: the body of the finding %s has no line %r. The template of the repository needs it: add the heading to the body" % (_cut(id), heading.strip())

        problem = severity_problem(entry["severity"], entry["operator"] == True)
        if problem != "":
            return "REFUSE: the finding %s: %s" % (_cut(id), problem)

    return ""

def _parked_problem(text, output, headings):
    """What is wrong with the output parked of the settle step, or an empty text."""
    return _decode_problem(text, "the output " + output, "[]") or _findings_form(json.decode(text), output, headings)

def _first_of_each(listed, seen):
    """The entries of an uncaused list with an id that seen does not hold, and each entry with no id. Each id goes into seen. The check of a lane and uncaused_text both read a list here."""
    kept = []
    for entry in listed:
        id = entry.get("id") if type(entry) == "dict" else None
        if id != None and id in seen:
            continue

        seen.append(id)
        kept.append(entry)

    return kept

def _uncaused_problem(text, name, headings):
    """What is wrong with the output uncaused of one lane, or an empty text."""
    problem = _decode_problem(text, "the output uncaused of " + name, "[]")
    if problem:
        return problem

    listed = json.decode(text)
    if type(listed) != "list":
        return "REFUSE: the output uncaused of a lane is not a JSON list. Write [] when the lane found no red that it did not cause"

    return _findings_form(_first_of_each(listed, []), "uncaused", headings)

def _lane_check(headings, name):
    """The output_check of a lane: its hold note, then its list of uncaused reds. A lane that holds writes no list."""
    def check(lane):
        problem = hold_check(lane)
        if problem or lane.hold != "":
            return problem

        return _uncaused_problem(lane.uncaused, name, headings)

    return check

def uncaused_text(implement, fixes):
    """The JSON list of the reds that the lanes did not cause: the output `uncaused` of the implement lane and of each fix lane, joined. An entry whose id an earlier lane already listed is left out, so two lanes that report one red file one item.
    An entry that is no object stays in the list, and file_parked refuses it. A text that is not JSON is refused with the name of the lane and the text itself."""
    joined = []
    seen = []
    lanes = [implement] + fixes
    for place in range(len(lanes)):
        lane = lanes[place]
        name = "the implement lane" if place == 0 else "fix lane %d" % place
        listed = decode_output(lane.uncaused, "the output uncaused of " + name, "[]")
        if type(listed) != "list":
            fail("REFUSE: the output uncaused of a lane is not a JSON list. Write [] when the lane found no red that it did not cause")

        joined += _first_of_each(listed, seen)

    return json.encode(joined)

def file_parked(project, parked, output = "parked", withheld = None, headings = []):
    """Files one issue for each finding that the review loop leaves open. `parked` is the output of the settle step, or the joined outputs `uncaused` of the lanes: a JSON list. `output` names it in a refusal, and a text that is not JSON is refused with that name and the start of the text.
    Each finding has an id (words in lower case joined by hyphens, the same for the same finding), a title, a body in the template of the repository,
    `found` (how the finding was found, with the commit and the exact command), a severity of P0 to P3, and `operator` (true when an operator hits it in normal use).
    The issue has no assignee, so the queue can give it out. The key is the id of the finding: a resume that files again returns the issue that exists.
    Every finding is checked before the first issue is filed, so a bad entry files nothing.
    `headings` is the setting vars.round.issue_headings: each heading must be a line of the body of each finding. An empty list turns the check off.
    `withheld` is a function for a foreign item: after the check it gets the count of the findings, files no issue, and writes the one comment of the item. A list with no finding calls nothing."""
    problem = _parked_problem(parked, output, headings)
    if problem:
        fail(problem)

    findings = json.decode(parked)

    if withheld != None:
        if len(findings) > 0:
            withheld(len(findings))

        return

    for entry in findings:
        item_create(
            name = "file-" + entry["id"],
            key = "finding-" + entry["id"],
            title = entry["title"],
            body = entry["body"].rstrip() + "\n\n## How it was found\n\n" + entry["found"].strip(),
            severity = entry["severity"],
            operator = entry["operator"] == True,
            forbid_text = public_rules(project),
        )

def ask_approval(id, head, pr, round_settings):
    """Asks the owner to approve the head of an item that the round lands, as the wait approve-<id>. The merge reads the answer from the record of the run: our own work lands only when a person
    answered `approve <head>` or the owner, a member or a collaborator approved the head in the forge. An answer after the timeout, or none, leaves the forge review as the only approval.
    A round with no vars.round.approvers asks nobody, and a pull request with no number cannot be asked in the forge."""
    if not pr or len(round_settings["approvers"]) == 0:
        return

    wait(
        "Approve %s at %s for the merge into the base? Answer `approve %s` on pull request %s." % (id, head, head, pr),
        name = "approve-" + id,
        timeout = APPROVAL_TIMEOUT,
        to = round_settings["approvers"],
        via = int(pr),
        choices = ["approve " + head],
    )

def intake_parent(id, base):
    """Reads the parent of the item and the pull requests on its branch before the intake. Returns struct(parent, stacked_on, orphan).
    stacked_on is the branch of the parent when the intake check accepts it beside `base`: the parent has an open pull request, or the parent merged and the pull request of the item merged into its branch,
    so the check stops the item as merged. orphan is the number of the pull request of the item that merged into the branch of a parent that was closed without a merge, else 0."""
    parent = item_read(name = "parent", of = "parent")
    plain = struct(parent = parent, stacked_on = "", orphan = 0)
    if parent.id == "":
        return plain

    states = [pull["state"] for pull in pr_history(name = "intake-parent-history", item = parent.id).pulls if pull["branch"] == parent.id]
    if "OPEN" in states:
        return struct(parent = parent, stacked_on = parent.id, orphan = 0)

    if len(states) == 0:
        return plain

    # An open pull request of the item, or one that merged into the base of the round, is the newer fact: the check reads it.
    # The history of a numbered item also holds each pull request that only names it. Only one on the branch of the item is its own.
    own = [pull for pull in pr_history(name = "intake-history").pulls if pull["branch"] == id]
    into_parent = [pull["number"] for pull in own if pull["state"] == "MERGED" and pull["base"] == parent.id]
    newer = [pull for pull in own if pull["state"] == "OPEN" or (pull["state"] == "MERGED" and pull["base"] == base)]
    if len(into_parent) == 0 or len(newer) > 0:
        return plain

    if "MERGED" in states:
        return struct(parent = parent, stacked_on = parent.id, orphan = 0)

    return struct(parent = parent, stacked_on = "", orphan = into_parent[0])

def parent_closed_stop(item, project, base, before):
    """Holds an item whose pull request merged into the branch of a parent that was closed without a merge: its change is not on the base, and a new lane would do the work a second time. It returns item_value."""
    reason = "The parent item %s was closed without a merge, and pull request #%d of this item is merged into its branch, so the change is not on %s. To do the work again, remove the parent from this item, release the hold and run beehest run %s." % (before.parent.id, before.orphan, base, item.id)
    item_stop(name = "parent-stop", step = "parent", code = PARENT_CODE, reason = reason)
    item_comment(name = "parent-closed", id = item.id, key = "parent-closed", text = reason, forbid_text = public_rules(project))
    item_status(name = "hold-parent", id = item.id, status = "hold")
    return item_value(item, "", False, "parent-closed", 0)

def stacked_landing(id, parent, base):
    """Says what the landing does with an approved item whose pull request is stacked on the branch of `parent`. Returns struct(accept, wait, stop).
    accept holds the keyword of preflight that accepts the branch of the parent as the base. wait is the reason to leave the item approved for a later pass: the pull request of the parent is open.
    stop is the reason to hold the item: the parent was closed without a merge, so the wait would never end. All are empty when the pull request is no longer based on the branch of the parent.
    A merged parent that left the pull request on its branch gives none, so the check stops the item on its base."""
    plain = struct(accept = {}, wait = "", stop = "")
    own = pr_history(name = "land-history-" + id, item = id).pulls
    if len([pull for pull in own if pull["state"] == "OPEN" and pull["branch"] == id and pull["base"] == parent]) == 0:
        return plain

    states = [pull["state"] for pull in pr_history(name = "land-parent-" + id, item = parent).pulls if pull["branch"] == parent]
    if "OPEN" in states:
        return struct(accept = {"stacked_on": parent}, wait = "waits for the parent item %s, whose pull request is open" % parent, stop = "")

    if "MERGED" in states or len(states) == 0:
        return plain

    return struct(accept = {"stacked_on": parent}, wait = "", stop = "the parent item %s was closed without a merge, and this pull request is still based on its branch. Move it to %s, and release the hold." % (parent, base))

def land(approved, project, round_settings, n, run):
    """Lands the approved items of a pass as one batch named round-land-<n>: one gate run on the union of their heads, and a split of the union when the gate is red.
    Each entry of `approved` has an item id, the full SHA that the review approved, and the verdict of the child run (`approved`). That verdict gates the entry here and nothing more: our own pull request
    lands only on the answer of a person to wait approve-<id>, or on an approving review of the head in the forge by the owner, a member or a collaborator. The review agent never approves its own work.
    The setting vars.round.merge, the stops before the work and the guards are those of the pipeline of one item.
    The branch of each pull request has the id of its item. Each item that the batch merged is recorded with record_merge.
    Returns host_losses, the count of the engine for the tree of the run (0 when the pass lands nothing), moved, which is true when an item merged or was put on hold,
    deferred, a list with the item and the reason of each deferred item, and landed, which is true when the round itself merged an item. A hand-off round never lands: the owner merges, so its landed is false. It gates the union first and marks only the members that the gate passed ready.
    A deferred item writes nothing, so a pass that only deferred has moved false and the round waits. The message of the waiting round names it.
    After a batch, the step round-integration-land-<n> writes the body of the integration pull request before a check stops the run, and `integration` is its result. It is None when no batch ran.
    tip is the commit of the base after the batch, empty when the round itself merged nothing."""
    if not round_settings["merge"]:
        return struct(host_losses = 0, moved = False, landed = False, deferred = [], reran = False, integration = None, tip = "")

    base = round_settings["base"]
    prs = []
    stopped = []
    parked = []
    parts = {}

    # The names of a project are checked in each title again: a title can change after the round opened the pull request, and the integration pull request copies it.
    check_titles = len(project.vars.get("private_names", [])) > 0 and patched("title-names")

    for entry in approved:
        id, head = entry.item, entry.head

        # A stacked item waits for its parent: its pull request is based on the branch of the parent, and no batch merges into that branch.
        # It keeps its approval and gets no comment and no hold.
        stacked = stacked_landing(id, entry.parent, base) if entry.parent else struct(accept = {}, wait = "", stop = "")

        # The stops of the pipeline of one item, for each item: merged, closed, branch gone, hold, draft, base, and a head that is not the reviewed one.
        # An item that stops is reported with its reason, and the other items still land.
        # The pull request of an approved item is still the draft that its run opened: the merge marks it ready, after this call. The number of that draft is no stop.
        # A child value with no draft number keeps the stop.
        own_draft = {"own_draft": entry.pr} if entry.pr else {}
        check = preflight(name = "intake-" + id, id = id, head = head, base = base, **stacked.accept)
        if check.ok:
            check = claim_stop(name = "intake-" + id, id = id, hold = "hold", own = {"logins": [round_settings["owner"]]}, **own_draft)
        if not check.ok:
            stopped.append(struct(item = id, reason = check.reason))
            continue

        if stacked.stop:
            stopped.append(struct(item = id, reason = stacked.stop))
            continue

        if stacked.wait:
            parked.append(struct(item = id, reason = stacked.wait))
            continue

        # A project that declares a changelog lands no item without an entry, as the merge of one item does.
        missing = changelog_missing(project.vars.get("changelog", ""), base, head, id, fetch = True)
        if missing != "":
            stopped.append(struct(item = id, reason = missing))
            continue

        named = title_problem(project, id) if check_titles else ""
        if named:
            stopped.append(struct(item = id, reason = named))
            continue

        parts[id] = entry.part

        # The merge accepts the draft that the run opened, and marks it ready after its guards. The hand-off marks any draft ready after the same guards.
        # The pull request closes the issues that its child returned: the body that pr_open wrote says the same, because the child chose both from the base of the pull request.
        prs.append(struct(item = id, head = head, closes = entry.closes, **own_draft))

    for skipped in stopped:
        item_comment(name = "stop-" + skipped.item, id = skipped.item, key = "rejected", text = skipped.reason, forbid_text = public_rules(project))
        item_status(name = "stop-hold-" + skipped.item, id = skipped.item, status = "hold")

    for waits in parked:
        print(deferred_line(waits))

    # The scope check: a pull request that closes an issue that is new since its first review waits for the owner. The owner answers the run `run` with "keep #N", and any other answer rejects the member here.
    # A rejected member gets the reason as a comment and the hold status, as a member that the merge rejects does. The check runs before the merge, so before the union gate.
    # A hand-off round lands nothing itself: the owner merges each pull request, so the round asks no scope question.
    held = struct(prs = prs, rejected = []) if round_settings["hand_off"] else hold_scope(name = "round-scope-%d" % n, prs = prs, run = run)
    prs = held.prs

    # The owner answers the approval of each member that stays. A hand-off round asks nothing: the owner merges in the forge.
    if not round_settings["hand_off"]:
        for pr in prs:
            ask_approval(pr.item, pr.head, getattr(pr, "own_draft", 0), round_settings)

    for refused in held.rejected:
        item_comment(name = "scope-no-" + refused.item, id = refused.item, key = "rejected", text = refused.reason, forbid_text = public_rules(project))
        item_status(name = "scope-hold-" + refused.item, id = refused.item, status = "hold")

    if len(prs) == 0:
        return struct(host_losses = 0, moved = len(stopped) > 0 or len(held.rejected) > 0, landed = False, deferred = parked, reran = False, integration = None, tip = "")

    # The closing line of each body is a bare closing keyword, which an older copy of this workflow never wrote off the trunk.
    rules = body_rules(project, base) if patched("land-body-rules") else public_rules(project, base)

    if round_settings["hand_off"]:
        # The owner merges, and no pull request is ready before the gate passed on the union of the members. The batch gates the union and splits a red one, and lands nothing: the members that it passed are the ones to mark ready.
        own = {"logins": [round_settings["owner"]], "emails": [round_settings["owner_email"]]}
        forbidden = rules + id_patterns([pr.item for pr in prs])
        gated = batch_merge(
            name = "round-gate-%d" % n,
            prs = prs,
            base = base,
            repo = project.repo,
            hold = "hold",
            own = own,
            gate_run = round_settings["union_gate"],
            forbid_text = forbidden,
            integration = round_settings["integration_pr"],
            land = False,
        )
        waiting = gated.deferred

        # The call runs the guards of the merge, marks each pull request that passes ready at its reviewed head, tells the owner, and waits until each one is merged, closed or a draft again.
        if len(gated.merged) > 0:
            handed = hand_to_owner(prs = [pr for pr in prs if pr.item in gated.merged], base = base, repo = project.repo, name = "round-land-%d" % n, own = own, hold = "hold", forbid_text = forbidden)
            waiting = waiting + handed.deferred

            # A note of the hand-off tells the owner what to know before the merge. It is no issue check that did not run.
            if handed.note != "":
                print(handed.note)

            out = struct(merged = handed.merged, rejected = gated.rejected + handed.rejected, flaky = gated.flaky, note = "", unproven = handed.unproven, findings = handed.findings, host_losses = gated.host_losses + handed.host_losses)
        else:
            out = struct(merged = [], rejected = gated.rejected, flaky = gated.flaky, note = "", unproven = [], findings = [], host_losses = gated.host_losses)
    else:
        out = batch_merge(
            name = "round-land-%d" % n,
            prs = prs,
            base = base,
            repo = project.repo,
            hold = "hold",
            own = {"logins": [round_settings["owner"]], "emails": [round_settings["owner_email"]]},
            gate_run = round_settings["union_gate"],
            forbid_text = rules + id_patterns([pr.item for pr in prs]),
            integration = round_settings["integration_pr"],
            parts = [pr.item for pr in prs if parts[pr.item]],
        )
        waiting = out.deferred

    # A deferred item has a cause that can pass, such as a check that still runs. It gets no comment and no hold, so a later pass takes it again.
    for deferred in waiting:
        print(deferred_line(deferred))

    # A member that failed a gate step once and passed on its confirm run landed. The round prints the step, because a flaky step is not a finding of the batch.
    for line in out.flaky:
        print(line)

    # A rejected item gets the reason as a comment and the hold status, so it does not come back until a person reads it.
    # With hand_off, a pull request that is closed, whose head moved after the ready mark, or that has a reason to wait is rejected, and a ready one is a draft again.
    for rejected in out.rejected:
        item_comment(name = "no-" + rejected.item, id = rejected.item, key = "rejected", text = rejected.reason, forbid_text = public_rules(project))
        item_status(name = "hold-" + rejected.item, id = rejected.item, status = "hold")

    heads = {entry.item: entry.head for entry in approved}
    for landed in out.merged:
        record_merge(project, landed, heads[landed], base, parts[landed])

    # Every merge is recorded before a sweep, so a sweep that fails leaves no merged item open.
    # With vars.ci_once set, the host gate ran on the union that the batch merged. The gate holds at the new tip when the landing proof leaves no merged member unproven on the base.
    # Then the sweep lets the run at the tip finish and starts a cancelled one again. With an unproven member, the sweep keeps the runs at the tip cancelled.
    # settings() refuses ci_once on a round that lands on the trunk, so the base here is an integration branch. With hand_off the owner merges, and the landing moved no branch.
    reran = False
    if ci_once(project) and len(out.merged) > 0 and not round_settings["hand_off"]:
        swept = sweep_runs("ci-sweep-land-%d" % n, base, "integration", tip = out.tip, gate_green = len(out.unproven) == 0)
        reran = len(swept.rerun) > 0

    # The forge can make a run after the last sweep of the candidate, so the landing reads the runs of each merged lane again.
    if ci_once(project):
        for landed in out.merged:
            sweep_runs("ci-sweep-merged-%d-%s" % (n, landed), landed, "lane")

    # The read of the issues after the batch. A note means the read did not run, which is not a pass: the round prints it in the run record, because the round has no item issue for a comment.
    # A finding stops the run. The batch has landed, so the owner fixes the state of the issues by hand.
    if out.note != "":
        print("the issue check did not run: " + out.note)

    # A merged item named in unproven is not on the base, and not on the vehicle commit. The owner reads the lines before any issue closes.
    stop = ""
    if len(out.unproven) > 0:
        stop = "REFUSE: the batch merged, but a member is not proven on the base. Check each one by hand:\n" + "\n".join(["item %s: %s" % (u.item, u.reason) for u in out.unproven])
    elif len(out.findings) > 0:
        stop = "REFUSE: the batch landed, but the issues are not as they must be. Fix the state of each issue by hand:\n" + "\n".join(out.findings)
    elif round_settings["acceptance"] != "" and len(out.merged) > 0:
        # The acceptance script runs on the build host against the round branch after each batch that landed something. A red script stops the run, as a finding does.
        accepted = gate(name = "round-acceptance-%d" % n, run = ["sh", round_settings["acceptance"]], host = "build", timeout = ACCEPTANCE_TIMEOUT)
        if not accepted.passed:
            stop = "REFUSE: the batch landed, but the acceptance script %s failed on %s. Read its output, then fix the round branch by hand:\n%s" % (round_settings["acceptance"], base, accepted.report)

    # The body lists each merged member, so it is written before the run stops.
    integration = round_integration(project, round_settings, "round-integration-land-%d" % n, stop = stop)

    return struct(host_losses = out.host_losses, moved = len(stopped) > 0 or len(held.rejected) > 0 or len(out.merged) > 0 or len(out.rejected) > 0, landed = len(out.merged) > 0 and not round_settings["hand_off"], deferred = parked + waiting, reran = reran, integration = integration, tip = "" if round_settings["hand_off"] else out.tip)

def title_problem(project, id):
    """Returns why the title of the open pull request of the item `id` may not be public, or an empty text. It gives the position of the pattern, and never the title or a name."""
    for pull in pr_history(name = "title-" + id, item = id).pulls:
        if pull["state"] == "OPEN" and pull["branch"] == id:
            if pull["title"] == "":
                return "The title of pull request %d is not shown to the run, so no check of its names is possible, and nothing of it merged. Check the title, merge it by hand, or close it." % pull["number"]

            hits = forbidden_patterns(text = pull["title"], forbid_text = public_rules(project))
            if hits:
                return "The title of pull request %d matches the forbidden pattern %d of the list, so nothing of it merged. The list holds the %d attribution patterns, then the names of vars.private_names. Rename the pull request, and release the hold." % (pull["number"], hits[0], len(ATTRIBUTION))

    return ""

def deferred_line(deferred):
    """The line that names a deferred item and its reason, in the run record and in the message of the round."""
    return "item %s is deferred: %s" % (deferred.item, deferred.reason)

def survival_rows(found, posted, numbers):
    """The merges of `found` (the merges of the result of merge_survival) that have a row that `posted` lacks. A row is one file of a merge that lost lines or is gone.
    Each one is a struct of `record`, its new rows as `posted` keeps them, and `line`, its row in the comment:
    the short commit id, the pull request and two counts. `numbers` maps the approved head of a member to the number of its pull request: a merge of another commit shows none."""
    merges = []
    for entry in found:
        subject = entry.subject.replace("|", "/")
        if len(subject) > SURVIVAL_SUBJECT:
            subject = subject[:SURVIVAL_SUBJECT] + "..."

        rows = [struct(text = "| %s | %s | %s | %d lines gone |" % (entry.merge[:12], subject, lost.file, lost.count), lines = lost.count, files = 0) for lost in entry.lost]
        rows += [struct(text = "| %s | %s | %s | file gone |" % (entry.merge[:12], subject, file), lines = 0, files = 1) for file in entry.deleted]
        new = [row for row in rows if row.text not in posted]
        if len(new) == 0:
            continue

        found_numbers = ["#%d" % numbers[parent] for parent in entry.parents[1:] if parent in numbers]
        lines, files = 0, 0
        for row in new:
            lines, files = lines + row.lines, files + row.files

        merges.append(struct(record = [row.text for row in new], line = "| %s | %s | %d | %d |" % (entry.merge[:12], (found_numbers + ["-"])[0], lines, files)))

    return merges

def report_survival(project, round_settings, n, pr, posted, approved):
    """Reads which lines of each merge of the round the tip of the round branch still has, and posts the merges with a loss that an earlier landing of the run did not post as one comment on the integration pull request `pr`.
    `posted` is the list of the rows that the run posted already, as `survival_rows` returns them: the call adds each new row, so the comment of a landing holds the new losses only. The range is the merges that the round branch has and the trunk lacks.
    The comment shows the commit, the pull request of a member of `approved` and counts, and the git commands that show the rest of a merge. It shows SURVIVAL_ROWS merges at most and says how many more there are.
    The read is a signal and never fails the round: a failed git call or a failed post is a line in the run record."""
    tip = base_tip(base = round_settings["base"], members = [], name = "survival-tip-%d" % n).commit
    found = merge_survival(name = "round-survival-%d" % n, base = "origin/" + project.base_branch, tip = tip)
    if found.error != "":
        print("the survival read did not run: " + found.error)
        return

    merges = survival_rows(found.merges, posted, {entry.head: entry.pr for entry in approved if entry.pr})
    if len(merges) == 0:
        return

    shown = merges[:SURVIVAL_ROWS]
    more = "" if len(merges) == len(shown) else "\n\n%d more merges are not shown." % (len(merges) - len(shown))
    posting = pr_comment(
        name = "round-survival-%d" % n,
        key = "survival-%d" % n,
        pr = pr,
        text = "After this landing, the tip of %s lacks lines that merges of the round added. Merges with a new loss: %d. Read each one. A later commit can rightly change a line, and a file that is gone may be a retirement. A pull request of `-` is a merge of no member of this landing. To see the files of a merge, run `git show -m --first-parent --stat <commit>`. To see all that changed since that merge, fetch and run `git diff <commit> origin/%s`.\n\n| Commit | Pull request | Lines gone | Files gone |\n|---|---|---|---|\n%s%s" % (round_settings["base"], len(merges), round_settings["base"], "\n".join([merge.line for merge in shown]), more),
        forbid_text = public_rules(project),
        failure = "return",
    )
    if posting.error != "":
        print("the survival comment was not posted: " + posting.error)
        return

    for merge in merges:
        posted.extend(merge.record)

def review_foreign(item, pr, project, round_settings):
    """Reviews the pull request `pr` of somebody else and returns the findings of the review, a list.
    The engine starts a foreign item only in the sandbox on a build host declared credentials = "none".
    A review agent writes the findings as the output `findings`, which the engine checks against FINDINGS_SCHEMA. The step pr_review posts one review at the head that pr_fetch returned, the head that the agent read, with a fixed sentence and the count of the findings, and never the text of the agent. The review requests changes when there is a finding."""

    # The engine fetches the head of the pull request with the hooks off. The review agent reads it in a read-only checkout at that head (at) and reaches no host.
    # The item folder stays as it is, so a later run of the item finds no code of somebody else there.
    # A command step would run on the credential-free host of a foreign run, which holds no item folder. GitHub keeps the head under refs/pull for a fork too.
    fetched = pr_fetch(name = "take-fetch", pr = int(pr))

    reviewed = agent(
        name = "take-review",
        prompt = "prompts/take_review.md",
        model = _model(round_settings, "take_review"),
        runner = _runner(round_settings, "take_review"),
        fallback = _fallback(round_settings, "take_review"),
        edits = False,
        at = fetched.head,
        label = "take review",
        outputs = {"findings": FINDINGS_SCHEMA},
        idle_timeout = _idle(round_settings),
        sandbox = sandbox(),
        inputs = {"item": item, "pr": pr, "facts": project},
    )
    findings = reviewed.findings

    # The review stands at the head that the agent read, the head that pr_fetch returned. A push after the fetch gives no review at a head that the agent did not read. The key makes a replay post it once.
    pr_review(
        name = "take-review-post",
        key = "take-review",
        pr = int(pr),
        head = fetched.head,
        event = "request_changes" if len(findings) > 0 else "comment",
        text = foreign_notes(item, project, int(pr), count = len(findings)).reviewed,
        forbid_text = public_rules(project),
    )

    return findings

def take_over(item, pr, author, project, round_settings):
    """Takes over the pull request `pr` of somebody else, in this order: the review, the notice, the grace period, the take.
    No entry calls it yet (#438). The engine starts a foreign item only in the sandbox on a build host declared credentials = "none". `author` is the author of the pull request, from the queue row.
    1. review_foreign reviews the pull request and posts one review at its head. The notice is refused until that review is on the pull request.
    2. The engine step pr_take posts, as the writer, the notice that asks the author for an answer, and refuses when the pull request is not stale (IDLE_HOURS), is ours, or is held by a take of another open run of the engine.
    3. The grace period (GRACE_HOURS) is a clock rule: the author has that long to answer KEEP or RELEASE. KEEP stops the item. RELEASE or no answer when the time is over goes on to the take.
    4. The step pr_take takes the pull request only when no one forbade it. It checks the clock itself as a second guard, and a take with replies that carry neither token is refused: the item then holds with the reason of the step, and a person reads the replies.
    The run of the item holds the claim, so the take writes none. A refusal of the step (code 2) ends the item with the lines it showed."""
    review_foreign(item, pr, project, round_settings)

    pr_take(name = "take-notice", pr = int(pr), me = round_settings["owner"], idle = IDLE_HOURS, grace = GRACE_HOURS, step = "apply")

    grace = wait(
        "The notice is on pull request %s. Answer KEEP to keep it, or RELEASE to hand it over. With no answer in %s hours, it is taken." % (pr, GRACE_HOURS),
        name = "take-grace",
        timeout = GRACE_HOURS + "h",
        to = [author],
        via = int(pr),
        choices = ["KEEP", "RELEASE"],
    )

    if grace.answer == "KEEP":
        return

    pr_take(name = "take-claim", pr = int(pr), me = round_settings["owner"], idle = IDLE_HOURS, grace = GRACE_HOURS, step = "take")

def answer_threads(pr):
    """Resolves the unresolved review threads of the pull request `pr` that the owner says the approved head answers, and returns the ids that it resolved.
    The merge refuses a pull request with an unresolved thread, so the lane asks before it returns. A pull request with no unresolved thread asks nothing.
    The question lists each thread by id, path and line, and holds no comment text. The answer is a list of thread ids, separated by spaces, and nothing else.
    If any word of the answer is no id of a listed thread, the lane resolves none and writes a line to the log. No answer in THREADS_TIMEOUT is an empty list, so it resolves none, and the merge guard keeps the pull request back."""
    read = pr_feedback(name = "threads-list", pr = pr)
    if len(read.threads) == 0:
        return []

    listed = "\n".join(["%s %s:%d" % (thread["id"], thread["path"], thread["line"]) for thread in read.threads])
    ruling = wait(
        "The review approved the head. These review threads of pull request %s are unresolved, and the merge refuses a pull request with one:\n%s\nAnswer with the ids of the threads that the head answers, separated by spaces. Write ids only." % (pr, listed),
        name = "threads-answered",
        timeout = THREADS_TIMEOUT,
    )
    words = ruling.answer.split()
    ids = [thread["id"] for thread in read.threads]
    unknown = [word for word in words if word not in ids]
    if len(unknown) > 0:
        print("answer_threads: the answer holds %d words that are no thread id (%s), so no thread is resolved" % (len(unknown), ", ".join(unknown)))

        return []

    return resolve_answered(name = "threads", answered = words, pr = pr)

def wontfix_text(ledger, heading, forbid_text = []):
    """The findings of the review ledger in the state wontfix, one line each with the id, the path, the text and the reason, after `heading`. It returns "" when there is none.
    `forbid_text` is the list of the step that posts the text. A finding that matches one of its patterns shows its id and the position of the pattern, and nothing else: the words of an agent do not end the run at the comment."""
    lines = []
    for entry in ledger:
        if entry["state"] != "wontfix":
            continue

        line = "- %s (%s): %s. Reason: %s" % (entry["id"], entry["path"], entry["text"], entry["reason"])
        hits = forbidden_patterns(text = line, forbid_text = forbid_text)
        lines.append("- %s: its text is only in the run record, because it matches the forbidden pattern %d of the list." % (entry["id"], hits[0]) if hits else line)

    if len(lines) == 0:
        return ""

    return heading + "\n".join(lines)

def wontfix_count(ledger):
    """The count of the findings of the review ledger in the state wontfix."""
    return len([entry for entry in ledger if entry["state"] == "wontfix"])

def open_text(ledger):
    """The findings of the review ledger in the state open, one line each with the id, the path and the text, for the question to the owner at the end of the rounds. It returns "" when there is none."""
    lines = ["- %s (%s): %s" % (entry["id"], entry["path"], entry["text"]) for entry in ledger if entry["state"] == "open"]
    return "\n\nThe open findings:\n" + "\n".join(lines) if lines else ""

# The length of the title of an issue that file_older files.
OLDER_TITLE_LIMIT = 100

def older_title(text):
    """The title of the issue for an older fault: the first line of the finding, cut at OLDER_TITLE_LIMIT characters."""
    line = (text.strip().split("\n")[0].strip()) or "an older fault with no text"
    points = list(line.codepoints())
    return line if len(points) <= OLDER_TITLE_LIMIT else "".join(points[:OLDER_TITLE_LIMIT - 3]) + "..."

def older_body(entry, item, project, pr, headings):
    """The body of the issue for an older fault. The text of the finding goes under the first heading of vars.round.issue_headings, and each other heading says that the review left it open."""
    where = "the change for item %s" % item.id if pr == 0 else "pull request %s#%d" % (project.repo, pr)
    sections = [heading.strip() for heading in headings] or ["## Problem"]
    found = "## How it was found"
    body = "%s\n\n%s\n\nPath: %s" % (sections[0], entry["text"].strip(), entry["path"] or "not named")
    for heading in sections[1:]:
        if heading != found:
            body += "\n\n%s\n\nThe review that found this fault left this part open." % heading

    return body + "\n\n%s\n\nA review of %s found this fault. The base has it too, so that change does not repair it." % (found, where)

def file_older(item, project, foreign, pr, ledger, headings):
    """Files one issue for each fault in the state older of the review ledger, and names the issues in one comment on the draft. The engine tests each text with public_rules before it files.
    A fault that cannot be filed stays in the ledger of the run, and the comment names its id for the owner. A comment that the forge refuses is printed, and the run goes on.
    A foreign item files nothing and copies no text of an agent: it gets the fixed sentence with the count."""
    older = [entry for entry in ledger if entry["state"] == "older"]
    if len(older) == 0:
        return

    filed = []
    kept = []
    for entry in older if not foreign else []:
        made = item_create(
            name = "older-" + entry["id"],
            key = "older-" + entry["id"],
            title = older_title(entry["text"]),
            body = older_body(entry, item, project, pr, headings),
            severity = "P2",
            failure = "return",
            forbid_text = public_rules(project),
        )
        if made.error == "":
            filed.append("#" + made.id if made.id.isdigit() else made.id)
        else:
            kept.append(entry["id"])
            print("the older fault %s was not filed: %s" % (entry["id"], made.error))

    lines = []
    if filed:
        lines.append("The review found faults that the base has too. This change does not repair them. The issues for them: %s." % ", ".join(filed))
    if kept:
        lines.append("Needs the owner: no issue could be opened for these older faults: %s. Their text is in the ledger of the run record, not here." % ", ".join(kept))

    posting = pr_comment(
        name = "older-faults",
        key = "older-faults",
        pr = pr,
        text = for_owner(foreign, "\n\n".join(lines), foreign_notes(item, project, pr, count = len(older)).older),
        failure = "return",
        forbid_text = public_rules(project),
    )
    if posting.error != "":
        print("the comment about the older faults was not posted: " + posting.error)

def for_owner(foreign, text, link):
    """Returns `link` when the item is foreign and `text` when it is not. Every write of agent text to the tracker or the forge passes through it: the credential of the owner makes a write read as the owner's words,
    so a foreign item gets a fixed sentence and never the text of an agent that the other account may have steered."""
    return link if foreign else text

def foreign_notes(item, project, pr, head = "", count = 0):
    """The fixed sentences that a foreign item gets in place of agent text, one for each kind of write. Each holds the item id, whole numbers, and the link `owner/repo#N` of the pull request when `pr` is not 0, and no text of an agent.
    `head` is the commit that the review approved, and `count` the number of findings that the sentence reports. The text that the sentences withhold stays in the run record, which the owner reads with `beehest status`."""
    where = "Item %s" % item.id if pr == 0 else "Item %s, pull request %s#%d" % (item.id, project.repo, pr)

    return struct(
        hold = "Needs the owner. The question, the options and the recommendation are in the run record, not here. %s." % where,
        rejected = "The review rejected the change. The text of the review is in the run record, not here. %s." % where,
        claimed = "A person claimed the item in a comment. The comment is named in the run record, not here. %s." % where,
        design = "A design step decided on the mechanism. The decision and the reason are in the run record, not here. %s." % where,
        approved = "The review approved the head %s. The plan is in the run record, not here. The review accepted %d findings as wontfix. %s." % (head, count, where),
        parked = "The review loop left %d findings open. They are in the run record, not here. %s." % (count, where),
        older = "The review found %d faults that the base has too. They are in the run record, not here. %s." % (count, where),
        reviewed = "The review of this pull request found %d findings. They are in the run record, not here. %s." % (count, where),
    )

def followup_sections(findings):
    """The body text of the five headings of FOLLOWUP_HEADINGS, each with the count of the findings of that class. It copies no finding text.
    A finding with no `class`, or a class that is none of the five, stops the run: the count under a heading must be true."""
    counts = {heading: 0 for heading in FOLLOWUP_HEADINGS}
    for finding in findings:
        heading = "## " + str(finding.get("class", ""))
        if heading not in counts:
            fail("REFUSE: a finding of the foreign review has no class among the five headings of the follow-up issue. Give each finding the field class, one of: fix not proven, claimed clause not pinned, dead code, wrong output, unpinned sibling.")
        counts[heading] += 1

    return "".join(["\n%s\n\n%d\n" % (heading, counts[heading]) for heading in FOLLOWUP_HEADINGS])

def foreign_followup(recorded, project):
    """Files one follow-up issue for the findings that a foreign review left open, once the reviewed pull request merged, and returns its id. It returns "" when it files nothing.
    The entry pipeline calls it for a merged pull request that a recorded foreign review left open findings on. The engine starts a foreign item only in the sandbox on a build host declared credentials = "none".
    `recorded` is the value of the foreign review run: `pr` is the number that the intake preflight gave, and `findings` the open findings of the review, each with an `id`, a `severity`, a `path`, a `text` and a `class`, one of the five headings of FOLLOWUP_HEADINGS.
    `project` is the value of facts().
    The body of the issue names the pull request and the count of the findings, then the five headings with the count of the findings of each class, and copies no finding text. The owner's credential files the issue, so a later read judges its body as the owner's text, and the text of a foreign review must not reach it.
    The step reads the state of that number. It does not look the pull request up again, so a branch that is not the item id and a base that is not vars.round.base change nothing.
    A review with no open findings files nothing, and so does a pull request that is still open or closed without a merge.
    The key holds the repository and the number and is shared by every run, so a second run on this host for the same pull request files no second issue.
    Two hosts that share one tracker can still file two issues for one pull request."""
    findings = recorded["findings"]
    if len(findings) == 0:
        return ""

    pr = recorded["pr"]
    if pr_state(name = "foreign-state", pr = pr).state != "MERGED":
        return ""

    return item_create(
        name = "foreign-followup",
        key = "foreign:%s:%d" % (project.repo, pr),
        shared = True,
        title = "Open review findings of the merged pull request #%d" % pr,
        body = "Pull request %s#%d merged with open review findings. Open findings: %d. The review posted a count only. Read the findings in the run record of the review.\n" % (project.repo, pr, len(findings)) + followup_sections(findings),
        forbid_text = public_rules(project),
    ).id

def record_merge(project, id, head, base, part = False):
    """Closes the issue of the item `id` that a batch merged into the round branch `base`, with the evidence: a comment, then the status closed. The tracker builtins do both,
    so the close does not depend on an agent, on the gh tool or on an integration pull request that exists (vars.round.integration_pr may be 0).
    With `part`, the review said that the change fixes a part of the item. The item stays open and goes on hold, so no pass takes it again before a person wrote the rest down.
    The count rows of the integration pull request are written by round_integration, not here."""
    item_comment(
        name = "merged-" + id,
        id = id,
        key = "merged",
        text = "Merged into %s at %s. The gate passed at that head and the review approved it." % (base, head),
        forbid_text = public_rules(project) + id_patterns([id]),
    )
    if part:
        item_comment(name = "part-" + id, id = id, key = "part", text = "This change fixes a part of this item, so the item stays open and on hold. Write what is left as a new item, then close this one.", forbid_text = public_rules(project))

    item_status(name = "closed-" + id, id = id, status = "hold" if part else "closed")

# The fields that each state of a result of round_sync must carry. The round acts on these states only.
SYNC_FIELDS = {
    "current": [],
    "synced": ["branch", "pr", "head", "base_tip"],
    "conflict": ["branch", "source"],
    "refused": [],
}

# The states of round_land after which the pass goes on. A moved base or a moved head lands nothing, and the next pass syncs again.
SYNC_LAND_STATES = ["landed", "stale", "head-moved"]

# Each reason that ends a pass before its queue audit, with what the owner does before `beehest round continue <base>`.
SYNC_REASONS = {
    "sync-conflict": "The agent did not resolve the conflict on the sync branch. Merge the branch that the sync step names into the sync branch, resolve and push.",
    "sync-refused": "The forge refused the merge for the workflow permission. Merge the trunk into the round branch by hand.",
    "sync-red": "The gate failed on the head of the sync branch. Read the gate of the sync pull request.",
    "sync-review": "The review did not approve the sync pull request. Its findings are in the reply of the step sync-review of the last pass: beehest status with the run id of the round lists the steps.",
    "host-loss": "The build host lost gate jobs, and no gate gave a verdict about the code. Check the host and its link.",
}

def sync_end(reason, host_losses = 0):
    """The end of a sync: the reason that holds the round, or an empty text, and the highest host_losses that a gate of the sync read."""
    return struct(reason = reason, host_losses = host_losses)

def sync_check(name, round_settings, project):
    """Runs one check of the trunk with the engine step round_sync `name`, as the writer, and returns the fields of its result as a dict, with the state set.
    A forge failure ends the run with the error of the step. A state the round does not know, or a field that its state needs and lacks, stops the run."""
    out = round_sync(name = name, base = round_settings["base"], trunk = project.base_branch)
    fields = {"state": out.state, "branch": out.branch, "source": out.source, "pr": str(out.number) if out.number else "", "head": out.head, "base_tip": out.base_tip}
    state = fields["state"]
    if state not in SYNC_FIELDS:
        fail("REFUSE: the result of %s has the state %r, which the round does not know. Check the round, then run it again." % (name, state))

    missing = [key for key in SYNC_FIELDS[state] if fields.get(key, "") == ""]
    if missing:
        fail("REFUSE: the %s result of %s has no %s. The fields are %r. Check the round, then run it again." % (state, name, ", ".join(missing), fields))

    return fields

def sync_land(item, project, round_settings, line, n, carried):
    """Puts the folder of the round at the head of a synced line, runs the gate command on it, reviews the sync pull request and lands it pinned to that head with the statuses of both.
    The gate has no base, so it runs the gate command only: no new-tests check and no mutation step. Its pin_base is the round base, so it reads the pin file there.
    A void gate with a host cause runs again as sync-gate-<n>-host-<k>, until the losses of this pass (the count of the engine for the tree of the run) and the `carried` losses of the passes before it reach HOST_LOSS_LIMIT.
    Returns sync_end with the reason sync-red, sync-review or host-loss when the pass must end, else an empty reason."""
    head = line["head"]
    for step, run in [("sync-fetch-%d" % n, ["git", "fetch", "origin", line["branch"]]), ("sync-checkout-%d" % n, ["git", "checkout", "--detach", head])]:
        if command(name = step, run = run).rc != 0:
            fail("REFUSE: the step %s could not put the folder of the round at the head %s of %s. Check the folder of the round. %s" % (step, head, line["branch"], restart_steps(item)))

    check = gate(name = "sync-gate-%d" % n, head = head, pin_base = round_settings["base"])
    losses = check.host_losses
    for k in range(1, HOST_LOSS_LIMIT + 1):
        if not is_host_void(check) or carried + check.host_losses >= HOST_LOSS_LIMIT:
            break

        check = gate(name = "sync-gate-%d-host-%d" % (n, k), head = head, pin_base = round_settings["base"])
        losses = max(losses, check.host_losses)

    if is_host_void(check):
        return sync_end("host-loss", losses)

    if not check.passed:
        return sync_end("sync-red", losses)

    review = agent(
        name = "sync-review-%d" % n,
        prompt = "prompts/sync_review.md",
        model = _model(round_settings, "sync_review"),
        runner = _runner(round_settings, "sync_review"),
        fallback = _fallback(round_settings, "sync_review"),
        label = "sync review",
        edits = False,
        pin = head,
        outputs = ["verdict"],
        output_tries = 2,
        # The folder is at the head of the sync, so the review reads local commits and reaches no host.
        idle_timeout = _idle(round_settings),
        sandbox = sandbox(),
        inputs = {"pr": line["pr"], "branch": line["branch"], "head": head, "base": round_settings["base"], "facts": project},
    )
    capped(review, "sync-review", item)
    if review.verdict != "approve":
        return sync_end("sync-review", losses)

    # The landing posts beehest/gate from this gate. It posts beehest/review on the head only when a person answered the wait below with `approve <head>`
    # or the owner, a member or a collaborator approved the head in the forge. The sync review agent does not approve the head.
    if len(round_settings["approvers"]) > 0:
        wait(
            "Approve the sync pull request %s at %s? Answer `approve %s`." % (line["pr"], head, head),
            name = "approve-sync-%s" % line["pr"],
            timeout = APPROVAL_TIMEOUT,
            to = round_settings["approvers"],
            via = int(line["pr"]),
            choices = ["approve " + head],
        )
    landed = round_land(name = "sync-land-%d" % n, pr = int(line["pr"]), head = head, base_tip = line["base_tip"], gate = check)
    if landed.state not in SYNC_LAND_STATES:
        fail("REFUSE: the landing of the sync pull request %s gave the state %r. Read the pull request. %s" % (line["pr"], landed.state, restart_steps(item)))

    if landed.state == "landed":
        round_integration(project, round_settings, "round-integration-sync-%d" % n)

    return sync_end("", losses)

def sync_trunk(item, project, round_settings, n, carried):
    """Merges a moved trunk into the round branch at the start of pass `n`, before its queue audit. Returns sync_end: a reason of SYNC_REASONS that ends the pass, or an empty reason, and the host_losses that its gate read. `carried` is the host losses of the passes before.
    A conflict gets the fetch of both branches, sync-resolve-fetch-<n>, one agent step, sync-resolve-<n>, on the sync branch, the push of its head by the engine, and then one more check. The tool merges the forge side and writes no checkout."""
    line = sync_check("sync-%d" % n, round_settings, project)

    if line["state"] == "conflict":
        # The round fetches both sides of the merge into the folder of the round, so the agent reaches no host.
        # The fetch sits behind patched. An open run that recorded the start of the resolve agent before the fetch step existed replays it with no fetch, so its agent works on what the folder already holds and reaches no host.
        fetch = "sync-resolve-fetch-%d" % n
        if patched(fetch) and command(name = fetch, run = ["git", "fetch", "origin", line["branch"], line["source"]]).rc != 0:
            fail("REFUSE: the step %s could not fetch %s and %s into the folder of the round. Check the folder of the round. %s" % (fetch, line["branch"], line["source"], restart_steps(item)))

        resolve = agent(
            name = "sync-resolve-%d" % n,
            prompt = "prompts/sync.md",
            model = _model(round_settings, "sync_resolve"),
            runner = _runner(round_settings, "sync_resolve"),
            idle_timeout = _idle(round_settings),
            fallback = _fallback(round_settings, "sync_resolve"),
            sandbox = sandbox(),
            inputs = {"branch": line["branch"], "source": line["source"], "base": round_settings["base"], "facts": project},
        )
        capped(resolve, "sync-resolve", item)

        # The agent has no credential, so the engine pushes the merge commit to the sync branch. With no lease, git takes the merge only as a fast forward of the sync branch.
        # A resolve that made no commit ends on the head it started on, which is not a commit of the sync branch, so a push of it would move the branch off its commits.
        if resolve.committed:
            since = ["origin/" + line["branch"], "origin/" + line["source"]]
            public_messages(project, item, "sync-%d" % n, resolve.head_sha, since, advice = "A new run makes this merge commit again.")
            push(name = "push-sync-%d" % n, branch = line["branch"], head = resolve.head_sha, expect = "")
        line = sync_check("sync-again-%d" % n, round_settings, project)

    # The sync branch is a lane branch: with vars.ci_once set, the runs that its commits started are not needed. A line with no branch wrote nothing.
    if ci_once(project) and line["branch"] != "":
        sweep_runs("ci-sweep-sync-%d" % n, line["branch"], "lane")

    state = line["state"]
    if state == "conflict":
        return sync_end("sync-conflict")

    if state == "refused":
        return sync_end("sync-refused")

    if state == "synced":
        return sync_land(item, project, round_settings, line, n, carried)

    return sync_end("")

def host_hold(seen, acked):
    """Returns host-loss when the engine counted HOST_LOSS_LIMIT host losses or more in the tree of the run, and a loss came after the last answer of the owner. Else an empty text."""
    if seen >= HOST_LOSS_LIMIT and seen > acked:
        return "host-loss"

    return ""

def round_message(base, reason, seen, idle, pr, deferred):
    """The text that a waiting pass returns: the reason that held the round when there is one, `seen`, the host losses that the round read, `idle`, the text that names why no item can move, and one line for each item in `deferred`.
    `base` is the branch of the round, which the command round continue names. `pr` is the integration pull request of the round. With 0 the text says that the round has no integration pull request."""
    empty = "" if pr != 0 else " The round branch has no commit that the trunk lacks, so there is no integration pull request."
    if reason == "":
        return "\n".join(["The round has no item it can move. %s%s Then run beehest round continue %s to check the queue again." % (idle, empty, base)] + [deferred_line(d) for d in deferred])

    if reason == "host-loss":
        return "The engine counted %d host losses in this round. %s%s Then run beehest round continue %s to go on. The round holds again after a newer loss." % (seen, SYNC_REASONS[reason], empty, base)

    return "The round did not merge the trunk into the round branch: %s. %s%s Then run beehest round continue %s to check the trunk again." % (reason, SYNC_REASONS[reason], empty, base)

def builder_message(base, stream, reason, seen, idle, kept, awaiting, merger):
    """The text that a waiting pass of a stream that does not merge returns: the reason that held it or the text that names why no item can move, one line for each approved item in `kept` that was not handed over,
    and the count of the items that this stream handed over and that `merger` has not started."""
    again = "Then run beehest round continue %s --stream %s." % (base, stream)
    if reason == "host-loss":
        head = "The engine counted %d host losses in this round. %s %s The round holds again after a newer loss." % (seen, SYNC_REASONS[reason], again)
    elif reason != "":
        head = "The stream is held: %s. %s %s" % (reason, SYNC_REASONS[reason], again)
    else:
        head = "The stream %s has no item it can move. %s %s" % (stream, idle, again)

    return "\n".join([head, "Handed items that await the stream %s: %d." % (merger, awaiting)] + kept)

def round_integration(project, round_settings, name = "round-integration", stop = ""):
    """Finds or creates the integration pull request from the round branch into the trunk, and returns its number and whether it merged. `name` is the name of the step.
    A round branch with no commit that the trunk lacks opens no pull request: the step answers the state EMPTY with number 0, and this function returns pr 0.
    The engine step integration_pull, run as the writer, uses vars.round.integration_pr when it is not 0, and returns `number` and `state`. The step makes the whole body again from the pull requests merged into the round branch, so a merge of an item or of a sync is never missing from it.
    The step writes the title from the text `title` on each run, with {count} replaced by the number of item pull requests merged into the round branch, as the table heading counts them. A sync adds none.
    The round runs it after each landing of items (round-integration-land-<n>), after each landing of a sync (round-integration-sync-<n>) and when the round has nothing to move.
    With `stop`, the reason that the run must end with, the step returns a failed write as a value, and the run ends with `stop` and then that cause."""
    title = "Integration round %s: {count} merged pull requests" % round_settings["base"].split("/")[-1]
    out = integration_pull(name = name, base = round_settings["base"], into = project.base_branch, pr = int(round_settings["integration_pr"]), title = title, failure = "return" if stop != "" else "raise", forbid_text = public_rules(project))
    if stop != "":
        fail(stop + ("\nThe body of the integration pull request was not written: " + out.error if out.error != "" else ""))

    if out.number == 0 and out.state == "EMPTY":
        return struct(pr = 0, merged = False)

    if out.number <= 0:
        fail("REFUSE: the step %s gave no pull request number. The state is %r" % (name, out.state))

    return struct(pr = out.number, merged = out.state == "MERGED")

def next_round(project, round_settings, pr):
    """Cuts the next round after the integration pull request `pr` of the old round merged. vars.round.next_base names the new round branch. vars.round.base is the old one.
    `pr` is the number that round_integration returned, so a round with vars.round.integration_pr 0 cuts with the pull request that the tool found.
    The engine step round_cut, run as the writer, refuses while the integration pull request is not merged and ends the item with its lines, so no round starts before the one before it ended."""
    round_cut(name = "round-cut", old = round_settings["base"], new = round_settings["next_base"], pr = int(pr), trunk = project.base_branch)

def record_base_reds(round_settings):
    """Writes the one record of the known base reds: the reds of vars.round.base_reds, the time and the tip of the base. Each new write replaces the file, so the file holds one record.
    vars.round.base_reds_file names the file, as a path from the folder of the round. The default is ../base-reds-<base>.md, with each "/" of the base written as _2F. It lies in the folder of the project, outside every item folder, so the gate sees a clean folder, and each round has its own file.
    The file is the record for the owner. A lane reads the same list from the data file of its step, because its sandbox cannot read this file."""
    base = round_settings["base"]
    tip = command(name = "base-tip", run = ["git", "rev-parse", "origin/" + base], stop_on_rc = [2]).stdout.strip()
    text = "# Known base reds\n\nMeasured at %s on the tip %s of %s.\n\n%s\n" % (now(), tip, base, "\n".join(["- " + red for red in round_settings["base_reds"]]))

    # Every lane reads the file, so the record is world-readable whatever the umask of the engine is. The path goes in the environment, so a path with a space stays one word.
    write(
        name = "base-reds",
        run = ["sh", "-c", 'umask 022 && exec tee -- "$BASE_REDS_FILE"'],
        env = {"BASE_REDS_FILE": round_settings["base_reds_file"]},
        stdin = text,
        timeout = WRITE_TIMEOUT,
    )

def derive_gate_list(project):
    """Derives the gate list of the round from the CI workflow files of vars.gate_files, and holds gate_steps to it by vars.gate_map. A project with no gate_files derives nothing.
    `beehest check gate-list` stops the round (exit code 2) when the files give no step, or when gate_map does not map each derived command exactly to gate_steps names.
    See the gate list section of docs/design/agent-runs.md."""
    files = project.vars.get("gate_files", [])

    if len(files) == 0:
        return

    if len(project.gate_steps) == 0:
        _vars_refuse("gate_files", "is set, but the project has no gate_steps. Set gate_steps in the project file, one named step for each command of the gate, and map each CI command to them in vars.gate_map.")

    steps = []
    for name in project.gate_steps:
        steps += ["--steps", name]

    command(name = "gate-list", run = ["beehest", "check", "gate-list"] + steps + ["--map", json.encode(project.vars.get("gate_map", {}))] + files, stop_on_rc = [2])

def queue_audit(item, project, round_settings, n, q):
    """Runs the agent step queue-audit-<n> after the queue read `q` of the pass and before every spawn, also when the queue is empty.
    The agent audits the rows and the open pull requests that the engine read, from the data file: it holds no forge tool and reads no forge itself."""
    agent(
        name = "queue-audit-%d" % n,
        prompt = "prompts/queue.md",
        model = _model(round_settings, "queue_audit"),
        runner = _runner(round_settings, "queue_audit"),
        fallback = _fallback(round_settings, "queue_audit"),
        edits = False,
        label = "queue audit",
        idle_timeout = _idle(round_settings),
        sandbox = sandbox(),
        inputs = {"item": item, "pass": n, "base": round_settings["base"], "facts": project},
        data = {"rows": q.rows, "pulls": q.pulls},
    )

def claim_audit(item, round_settings, comments):
    """Returns the reason that an agent gives for holding the item, or an empty text. The agent reads the comments of the item, as item_read gives them, and judges whether a person claimed the item in words.
    A comment of the owner claims nothing for another person, and a comment with a withheld text cannot be read, so the agent starts only when a comment of another account has a text. The agent holds no forge tool."""
    numbered = [{"number": i + 1, "text": c["text"], "foreign": c["foreign"]} for i, c in enumerate(comments)]
    if len([c for c in numbered if c["foreign"] and c["text"] != ""]) == 0:
        return ""

    return agent(
        name = "claim-audit",
        prompt = "prompts/claim.md",
        model = _model(round_settings, "queue_audit"),
        runner = _runner(round_settings, "queue_audit"),
        fallback = _fallback(round_settings, "queue_audit"),
        edits = False,
        outputs = ["hold"],
        label = "claim audit",
        idle_timeout = _idle(round_settings),
        sandbox = sandbox(),
        inputs = {"item": item},
        data = {"comments": numbered},
    ).hold

def comment_data(comments):
    """The comments of the item as keys of the data of the plan, the implementer, each fix and each review. `comments` are the rows of item_read.
    A comment of the owner is a part of the item. The text of any other account never goes into the data, also when the run may hold it: `comments_withheld` counts those comments.
    A comment that the engine wrote is left out, because it can hold the words of an agent. An answer to the domain question is left out, because it has its own key.
    The text is at most COMMENT_LIMIT characters, and the newest comments stay. `comments_cut` holds the numbers of the comments that are not whole.
    A row with no `engine` comes from a read of an older build. Nobody can tell who wrote its words, so the data gets no key and the run goes on as it began."""
    if len([c for c in comments if "engine" not in c]) > 0:
        return {}

    given, cut, room = [], [], COMMENT_LIMIT
    for number, comment in reversed(list(enumerate(comments, 1))):
        text = comment["text"].strip()
        if comment["foreign"] or comment["engine"] or text in DOMAIN_OPTIONS:
            continue

        letters = list(text.codepoints())
        if len(letters) > room:
            cut.append(number)
            text = "".join(letters[:room]) if len(given) == 0 else ""
        room = max(room - len(letters), 0)
        if text != "":
            given.append({"number": number, "text": text})

    return {"comments": list(reversed(given)), "comments_withheld": len([c for c in comments if c["foreign"]]), "comments_cut": list(reversed(cut))}

def comments_read(data):
    """The sentences of the approval comment that say which comments the change answers. They hold numbers and no text of a comment. The text is empty when the data has no comments."""
    if "comments" not in data:
        return ""

    cut = data["comments_cut"]
    whole = len([c for c in data["comments"] if c["number"] not in cut])
    text = "The run read the comments of the item once, before the change: %d of the owner in full, %d of other accounts left out." % (whole, data["comments_withheld"])
    if len(cut) > 0:
        text += " These comments of the owner did not fit in full: %s." % ", ".join([str(number) for number in cut])

    return text + " A later comment is not part of this change, unless it answers a question of the run.\n\n"

def public_plan(data, text):
    """The plan as the approval comment shows it: only the text above its section Points, which is the last one, because that section can hold the words of a comment.
    The plan is not shown when nobody can tell that the text above holds no point: the first line that starts with the word points is no heading or stands in a code block, no text stands above it, or that text names a comment by its number, as a point does.
    A run whose data has no comments shows the plan as it is."""
    if "comments" not in data:
        return "The plan:\n\n" + text

    lines = text.replace("\r\n", "\n").replace("\r", "\n").split("\n")
    found = [i for i, line in enumerate(lines) if " ".join(line.split()).lstrip(TITLE_MARKS).lower().startswith("points")]
    end = found[0] if found else 0
    above = "\n".join(lines[:end]).strip()
    fences = [line for line in lines[:end] if line.strip().startswith("```") or line.strip().startswith("~~~")]
    numbers = [c["number"] for c in data["comments"]] + data["comments_cut"]
    named = [number for number in numbers if "comment %d" % number in " ".join(above.lower().split())]
    if above == "" or not lines[end].startswith("#") or len(fences) % 2 == 1 or named:
        return "The plan is not shown here, because the run cannot tell which part of it holds no point of a comment."

    return "The plan above its section `## Points`:\n\n" + above

def domain_audit(item, round_settings):
    """Returns the one domain that the item asks a feature for, in the words of the agent, or an empty text. The agent reads the title and the body and holds no forge tool."""
    # Every item gets this step, so a project that names a runner for its lane steps must not need one more setting: with no runner of queue_audit, the step runs as the plan step does.
    step = "plan" if _runner(round_settings, "queue_audit") == "" and _runner(round_settings, "plan") != "" else "queue_audit"
    audit = agent(
        name = "domain-audit",
        prompt = "prompts/domain.md",
        model = _model(round_settings, step),
        runner = _runner(round_settings, step),
        fallback = _fallback(round_settings, step),
        edits = False,
        outputs = ["hold"],
        label = "domain audit",
        sandbox = sandbox(),
        inputs = {"item": item},
        idle_timeout = _idle(round_settings),
    )
    capped(audit, "domain-audit", item)
    return audit.hold.strip()

def changed_lines(old, new):
    """What changed between the two texts, for the owner: the lines that only one of them has, as quoted data, at most CHANGED_LINES of each text, each cut at CHANGED_LINE_LIMIT characters.
    When no line shows the change, a sentence says so."""
    shown = []
    for word, lines, others in [("Removed", old.splitlines(), new.splitlines()), ("Added", new.splitlines(), old.splitlines())]:
        only = [line for line in lines if line.strip() != "" and line not in others]
        shown += ["%s: %s" % (word, json.encode("".join(list(line.codepoints())[:CHANGED_LINE_LIMIT]))) for line in only[:CHANGED_LINES]]
        if len(only) > CHANGED_LINES:
            shown.append("%s: %d more lines" % (word, len(only) - CHANGED_LINES))

    if len(shown) == 0:
        return "Only blank lines, the order of the lines or repeated lines changed."

    return "The changed lines, quoted from the item:\n" + "\n".join(shown)

def earlier_ruling(item):
    """The answer to build that an earlier run of the item took from the owner, as a struct. `answer` is empty when the owner has to answer again: no run asked, the owner refused, or the item has another title or body than the one that the owner answered for.
    `reason` says why an answer to build does not stand, with no text of the item. `lines` is changed_lines of the two texts, and it goes to the owner only."""
    earlier = earlier_reads(kind = "wait", name = "domain-answer").reads
    if not earlier or earlier[0]["answer"] == DOMAIN_REFUSED:
        return struct(answer = "", reason = "", lines = "")

    read = earlier[0]
    title, body = read.get("title", ""), read.get("body", "")
    changed = [part for part, same in [("the title", title == item.title), ("the body", body == item.body)] if not same]

    # A run that took an earlier answer by the old rule keeps it, and so does each step that follows.
    if not patched("domain-answer-text") or not changed:
        return struct(answer = read["answer"], reason = "", lines = "")

    if title == "":
        return struct(answer = "", reason = "An earlier answer has no record of the text that it was for, so it does not stand.", lines = "")

    return struct(answer = "", reason = "Since an earlier answer, %s of the item changed, so that answer does not stand." % " and ".join(changed), lines = changed_lines(title + "\n" + body, item.title + "\n" + item.body))

def ask_domain(item, project, foreign, subject, earlier, people):
    """Asks the owner about an item that asks a feature for one domain, and returns the option that the owner chose. The wait has no deadline, so no default answers it.
    `earlier` is the earlier_ruling of the item: the question says why an earlier answer does not stand. `people` is hold_people of the item.
    The comment has its own key: hold_item writes one note for each run, and a later hold of a lane would lose its note."""
    question = "This item asks for behavior for one domain: %s. The product stays general. Do you want it?" % subject
    if earlier.reason != "":
        question += " " + earlier.reason
    note = "\n".join(["Needs the owner: " + question, "", "Options:"] + ["%d. %s" % (n + 1, option) for n, option in enumerate(DOMAIN_OPTIONS)])
    item_comment(name = "domain-note", id = item.id, key = "domain-note", text = for_owner(foreign, note, foreign_notes(item, project, 0).hold), forbid_text = public_rules(project))
    if earlier.lines != "":
        note += "\n\n" + earlier.lines
    ruling = wait(note, name = "domain-answer", choices = DOMAIN_OPTIONS, holds = item.id, **asked_people(people, item.id))
    item_status(name = "domain-open", id = item.id, status = "open")
    return ruling.answer

def answered(data, held):
    """Adds the question of a hold of a lane, the answer and who gave it to the key `answers` of the data of the later reviews and fixes. `by` is empty when the record names nobody."""
    data["answers"] = data.get("answers", []) + [{"question": held.note, "answer": held.answer, "by": held.by}]

def hold_people(item, round_settings):
    """The logins of vars.round.hold_people, who alone may answer a hold of the item. Each one answers with a comment on the issue of the item, so an item that is no issue is refused here, before any agent starts."""
    people = round_settings["hold_people"]
    if people and issue_number(item.id) == 0:
        _round_refuse("hold_people", "is set, and the item %s is no issue number, so nobody can answer a hold with a comment on it. Remove the key, or run an item that is an issue." % item.id)

    return people

def draft_said(lane, last):
    """The title and the text of the draft that the lane wrote. An empty one keeps the one of `last`, and a title is one line."""
    title = getattr(lane, "pr_title", "").strip().split("\n")[0].strip()
    text = getattr(lane, "pr_text", "").strip()
    return {"title": title or last["title"], "text": text or last["text"]}

def draft_closes(said):
    """The issues that the title or the text of the draft closes with a keyword. Only the closing line of the run may close an issue."""
    return closing_references(text = said["title"] + "\n" + said["text"])

def draft_problem(project, base, said):
    """The finding about the words of a lane that the draft may not hold, or an empty text. It names the positions of the forbidden patterns and never the text that matched."""
    refs = draft_closes(said)
    if refs:
        return "The text of the pull request closes %s with a closing keyword. The run writes the closing line itself. Write the outputs `pr_title` and `pr_text` again without the keyword." % ", ".join(refs)

    hits = forbidden_patterns(text = said["title"] + "\n" + said["text"], forbid_text = public_rules(project, base))
    if hits:
        return "The text of the pull request matches these forbidden patterns of the list, counted from 1: %s. The list holds the %d attribution patterns, then the names of vars.private_names, then the closing keywords. Write the outputs `pr_title` and `pr_text` again without that text." % (", ".join([str(hit) for hit in hits]), len(ATTRIBUTION))

    return ""

def draft_words(project, base, item, implement, line, review_line):
    """The words of the draft of the item as a dict: `said`, the last title and text that a lane wrote, `written`, the ones that the run knows on the forge or None, `shown`, the ones that a full review reads or None, `failed`, whether the last edit failed, `line`, the closing line, and `edits`, the number of the edits.
    A lane that wrote none gets a neutral sentence, never the text of the issue: that text says what was asked, not what the change does. Words with a draft_problem open as the neutral ones, and the check of the lane report sends them back."""
    neutral = {"title": "Work on %s#%s" % (project.repo, item.id), "text": "The implement step wrote no description of this change. The commits and the review say what it does."}
    said = draft_said(implement, neutral)
    written = neutral if draft_problem(project, base, said) != "" else said
    return {"said": said, "written": written, "shown": written, "failed": False, "line": line, "edits": 0, "review_line": review_line}

def draft_failed_text(review, forbid_text):
    """What the approval comment says about a draft whose last edit failed: that it failed, and the reply of the last review. The review prompt puts each wrong sentence of the text that stands there into that reply.
    `forbid_text` is the list of the step that posts the text. A reply that matches one of its patterns stays in the run record, so the words of an agent do not end the run at the comment."""
    reply = review.text.strip()
    if reply == "":
        return DRAFT_EDIT_FAILED

    hits = forbidden_patterns(text = reply, forbid_text = forbid_text)
    if hits:
        return DRAFT_EDIT_FAILED + " The reply of the last review is only in the run record, because it matches the forbidden pattern %d of the list." % hits[0]

    return DRAFT_EDIT_FAILED + " The reply of the last review:\n\n" + reply

def text_above(body, line):
    """The body of a pull request without the closing line at its end."""
    body = body.replace("\r\n", "\n").strip()
    return body[:-len(line)].strip() if line != "" and body.endswith(line) else body

def write_words(project, base, words):
    """Writes the last words of the lanes to the draft when they changed or the last edit failed, and returns the finding that sends the lane back, or an empty text.
    The edit names the words that the run wrote last, so the words that a person wrote on the forge since then stay. An edit that the forge refuses is printed, and the next check tries again.
    After a failed edit, `shown` holds the words that stand on the forge, or None when the forge did not give them."""
    said = words["said"]
    problem = draft_problem(project, base, said)
    if problem != "":
        return problem

    written = words["written"]
    if said == written and not words["failed"]:
        return ""

    words["edits"] += 1
    expected = {"expect_title": written["title"], "expect_body": with_line(written["text"], words["line"])} if written != None else {}
    edit = pr_edit(name = "draft-text-%d" % words["edits"], title = said["title"], body = with_line(said["text"], words["line"]), failure = "return", forbid_text = body_rules(project, base) if words["review_line"] else public_rules(project, base), **expected)
    words["failed"] = edit.error != ""
    if not words["failed"]:
        words["written"] = said
        words["shown"] = said
        return ""

    print("the edit of the draft failed: " + edit.error)
    stands = {"title": edit.title, "text": text_above(edit.body, words["line"])} if edit.number != 0 else None
    words["shown"] = dict(stands, edit_failed = True) if stands != None else None

    # The body can be written and the title not. The next edit then expects the body of this one.
    if edit.changed:
        words["written"] = stands

    return ""

def show_draft(data, words):
    """Puts the words that stand on the forge into the data of the reviews. When the run does not know them, the data holds none."""
    if words["shown"] != None:
        data["draft"] = words["shown"]
    else:
        data.pop("draft", None)

def ready_items(q, round_settings, busy):
    """Returns the ids of the rows of the queue `q` that this pass may start, in the order of the rank rule, up to the free slots and to vars.round.lane_cap less `busy`,
    the open lanes of the round that hold a place. The queue read applies vars.round.label. The item list vars.round.items is applied here, to the rows."""
    places = max(0, min(q.free, round_settings["lane_cap"] - busy))
    return [r.item for r in rank(listed_rows(q, round_settings), round_settings["owner"])][:places]

def listed_rows(q, round_settings):
    """Returns the rows of the queue `q` that the round handles: every row, or the rows of vars.round.items."""
    listed = round_settings["items"]
    return [r for r in q.rows if len(listed) == 0 or r.item in listed]

def approved_runs(q, round_settings):
    """Returns the runs to land from the queue `q`: a done row of the round whose last run approved a head. The last run of a row is the one record, so a run that a child of the round
    made and a run that the owner started with `beehest run` land the same way. A row on hold is not done, so an item that a rejected landing held is offered once. It returns nothing when the round lands nothing."""
    if not round_settings["merge"]:
        return []

    found = []
    for r in listed_rows(q, round_settings):
        value = r.value
        if type(value) == "dict" and value.get("approved") == True and value.get("head", "") != "":
            found.append(struct(item = r.item, head = value["head"], approved = True, pr = value.get("pr", 0), closes = value.get("closes", []), parent = value.get("parent", ""), part = value.get("part", False)))

    return found

def full_commit(text):
    """Says whether the value is a full commit id: 40 lower-case hexadecimal digits."""
    return type(text) == "string" and len(text) == 40 and [c for c in text.elems() if c not in "0123456789abcdef"] == []

def approved_by(value, stream):
    """Says whether the value of a run is an approval that `stream` gave: approved, at a full head, with the number of its pull request."""
    return type(value) == "dict" and value.get("stream") == stream and value.get("approved") == True and full_commit(value.get("head")) and type(value.get("pr")) == "int" and value["pr"] > 0

def hand_over(q, stream, project, round_settings, n):
    """Hands each done row of the queue `q` that `stream` approved to the merging stream. Returns whether a label moved, and in `kept` one line for each approved row that stays, with its cause.
    The note goes on the pull request first and the label moves last. The row leaves the queue of this stream only with the label, so a pass that ended between the two leaves the row here, and the next pass finishes it.
    A key holds for one run only, so the pass reads the reviews first and posts no second note. The note is a review comment at the approved head: the forge refuses it when the head moved, and then the label stays.
    The note and the label are for people. The merging stream takes the hand-off from the record of the run (handed_record), and reviews and gates the pull request itself."""
    merger = round_settings["merge_stream"]
    label = round_settings["streams"][merger].get("label", "")
    moved = False
    kept = []
    for r in listed_rows(q, round_settings):
        if type(r.value) != "dict" or r.value.get("approved") != True:
            continue

        cause = ""
        if label == "":
            cause = "the stream %s selects its items by a list and has no label. Add the item to vars.round.streams.%s.items" % (merger, merger)
        elif not approved_by(r.value, stream):
            # A run from before the round had streams names none. The merging stream reads such a run as its own, so it lands the approval once the item is in its queue.
            cause = "the record of its run is no approval of the stream %s. Put the label %s on it by hand" % (stream, label)
        elif issue_number(r.item) == 0:
            cause = "its id is no issue number, so the engine cannot move its label. Put the label %s on it by hand" % label
        else:
            edit = _hand_row(r, stream, merger, label, project, round_settings, n)
            cause = edit.error
            moved = moved or edit.changed

        if cause != "":
            kept.append("Item %s is approved and not handed to %s: %s" % (r.item, merger, cause))

    return struct(moved = moved, kept = kept)

def _hand_row(r, stream, merger, label, project, round_settings, n):
    """Writes the note and the label move of one row. Returns the result of the label move, or the error of the note with changed false."""
    head = r.value["head"]
    pr = r.value["pr"]
    note = "Handed from %s at %s to %s." % (stream, head, merger)
    reviews = pr_feedback(name = "handed-notes-%s-%d" % (r.item, n), pr = pr).reviews
    if [v for v in reviews if not v["foreign"] and v["commit"] == head and note in v["text"]] == []:
        posted = pr_review(name = "handed-note-%s-%d" % (r.item, n), key = "handed:" + head, pr = pr, head = head, event = "comment", text = note, forbid_text = public_rules(project), failure = "return")
        if posted.error != "":
            return struct(changed = False, error = posted.error)

    own = round_settings["label"]
    return tag_pull(name = "handed-label-%s-%d" % (r.item, n), number = issue_number(r.item), add = [label], remove = [own] if own != "" else [], forbid_text = public_rules(project))

def awaiting_merger(stream, round_settings, n):
    """Returns the count of the items of the merging stream whose last run is still the approval of `stream`: the merging stream has not started them."""
    merger = round_settings["merge_stream"]
    items = _stream_items(merger, round_settings["streams"][merger], "round-awaiting-%d" % n)
    if len(items) == 0:
        return 0

    return len([run for run in run_read(items = items, name = "round-awaiting-runs-%d" % n).runs if approved_by(run["value"], stream)])

# Each reason that a listed item does not move, by the state of its row, with the step of the owner. missing is an item with no row. A ready row shows here only when the items queue has no free slot.
ITEM_CLAUSES = {
    "failed": "Listed item {item} is failed: run beehest resume {item}. If the resume refuses the run, run beehest cancel {item}, and the next pass starts a new attempt.",
    "hold": "Listed item {item} is on hold: take the hold off the item or its pull request.",
    "assigned": "Listed item {item} is on hold: it is {reason}, and vars.round.owner is {owner}. Remove that assignee, or set vars.round.owner to that login.",
    "stopped": "Listed item {item} stopped at {step} with the output \"{reason}\". Fix the cause and run beehest run {item}: it starts a new attempt. beehest cancel does not reach a stopped run.",
    "done": "Listed item {item} is done.",
    "delivered": "Listed item {item} is delivered: a merged pull request closes it on the integration branch. Close the issue, or reopen the work with beehest run {item}.",
    "running": "Listed item {item} has an open run outside this round: beehest status shows it.",
    "ready": "Listed item {item} is ready, and the items queue has no free slot.",
    "missing": "Listed item {item} is not in the queue: it is closed, or it does not carry vars.round.label.",
    "missing_stream": "Listed item {item} is not in the queue of this stream: it is closed, or another stream owns it.",
}

# What a person does after a stop of a handed item. run_read gives no value of a stopped run, so the next attempt is no hand-off: it takes the whole lane, and its intake stops at a draft.
HANDED_AGAIN = "A stop ends the hand-off of an item that another stream built. If its pull request is still a draft, mark it ready before beehest run: the new attempt plans, implements and reviews the item again."

def idle_reason(q, round_settings):
    """Returns the text that names why the pass of the queue read `q` moved no item: one clause for each listed item with its state and the step of the owner, or the count of the rows in each state when the round has no item list.
    A stopped item of the merging stream can be one that another stream handed over, so the text of that stream ends with HANDED_AGAIN."""
    stops = [r for r in listed_rows(q, round_settings) if r.state == "stopped"]
    after = " " + HANDED_AGAIN if round_settings["streams"] and round_settings["merge"] and len(stops) > 0 else ""
    listed = round_settings["items"]
    if len(listed) == 0:
        counts = {}
        for r in q.rows:
            counts[r.state] = counts.get(r.state, 0) + 1

        head = "The queue has no ready row." if counts.get("ready", 0) == 0 else "The items queue has no free slot."
        failed = [r.item for r in q.rows if r.state == "failed"]
        steps = " Failed: %s. Run beehest resume for each, or beehest cancel when the resume refuses the run." % ", ".join(failed) if len(failed) > 0 else ""
        stopped = ["%s at %s with the output \"%s\"" % (r.item, r.stop_step, r.stop_reason) for r in stops]
        steps += " Stopped: %s. Fix each cause, then run beehest run for each item: it starts a new attempt." % "; ".join(stopped) if len(stopped) > 0 else ""
        return "%s Rows: %d ready, %d failed, %d stopped, %d on hold, %d done, %d running.%s" % (head, counts.get("ready", 0), counts.get("failed", 0), counts.get("stopped", 0), counts.get("hold", 0), counts.get("done", 0), counts.get("running", 0), steps) + after

    rows = {r.item: r for r in q.rows}
    missing = "missing_stream" if round_settings["streams"] else "missing"
    clauses = []
    for item in listed:
        row = rows.get(item)
        clause = "assigned" if row != None and row.state == "hold" and row.stop_reason.startswith("assigned to ") else (missing if row == None else row.state)
        clauses.append(ITEM_CLAUSES[clause].format(item = item, step = "" if row == None else row.stop_step, reason = "" if row == None else row.stop_reason, owner = round_settings["owner"]))

    return " ".join(clauses) + after

# A bound for the chain of passes of one run of the round item: a pass ends one run or starts one, so the bound is far above the work of any real round.
MAX_PASSES = 500

# The passes that the requeue timer adds to the bound, so that a round that waits for a long time on its children never uses the bound up. At a requeue of one minute they cover 69 days.
MAX_TIMER_PASSES = 100000

def round(item):
    """One pass of the round. `item` is the round itself, an id that no tracker row uses. The round runs as a chain of passes: each pass runs once, and a pass that has more to do ends with next_pass.
    round_pass reads the number of the pass and the state that the pass before it carried. The run of the round item is pass 0: it records the base reds, derives the gate list and asks for pass 1. A pass of a number above 0 is round_work.
    `beehest round continue <base>` is a new run of the round item, so it is a new pass 0. It sets `acked` to `seen` and clears the held reason, as the answer of the owner did when the round waited in the run."""
    project = facts()
    round_settings = settings(project, _round_stream(item, project))
    p = round_pass(name = "round-pass")
    if p.number == 0:
        return round_start(project, round_settings, p)

    return round_work(item, project, round_settings, p)

def _round_stream(item, project):
    """Returns the stream of the round item: item.stream for stream/<name>/<base>, empty for round/<base>. A project with streams refuses round/<base>, and a project with none refuses stream/<name>/<base>: one project, one base, one run chain for each stream."""
    block = project.vars.get("round")
    streams = block.get("streams") if type(block) == "dict" else None
    if not streams and item.stream != "":
        fail("REFUSE: vars.round.streams is not set, so start the round as round/%s, not %s. Remove --stream, or write vars.round.streams." % (item.id.split("/", 2)[2], item.id))

    if streams and item.stream == "":
        fail("REFUSE: vars.round.streams is set, so start each stream as stream/<name>/%s: run beehest round continue %s --stream <name>." % (item.id[len("round/"):], item.id[len("round/"):]))

    return item.stream

def round_start(project, round_settings, p):
    """Pass 0, the run of the round item. It starts no sync and no item. When vars.round.next_base is set and the integration pull request is merged, it cuts the next round and asks for no pass. Else it records the base reds, derives the gate list and asks for pass 1 with the state that the last pass of the round carried.
    The pass before a continue waited and recorded no state of its own, so `acked` is set to `seen` here: the hold for the host losses that the owner has read does not come back at once. The held reason is cleared."""
    # A continue after the merge of the integration pull request cuts the next round and starts no pass. Only the merging stream cuts.
    if round_settings["next_base"] != "" and merging_pass(round_settings):
        integration = round_integration(project, round_settings, "round-integration-cut")
        if integration.merged:
            next_round(project, round_settings, integration.pr)

            return {"state": "cut", "base": round_settings["next_base"]}

    record_base_reds(round_settings)
    derive_gate_list(project)
    next_pass(held = "", seen = p.seen, acked = p.seen, posted = p.posted, name = "round-next-0")

    return {"state": "running", "base": round_settings["base"]}

def merging_pass(round_settings):
    """Says whether this pass writes to the base: the trunk sync, the landing, the integration pull request and the cut. A round with no streams does, and so does the merging stream.
    The answer sits behind patched. An open pass of another stream that the old file started recorded those steps, so it replays them. Each run calls this function once."""
    return not round_settings["streams"] or round_settings["merge"] or not patched("non-merging-pass")

def round_work(item, project, round_settings, p):
    """Pass `p.number` of the round, with one child run (the entry pipeline) for each item.
    The pass is sync-<n> (sync_trunk), round-queue-<n>, queue-audit-<n> on the rows of that read, round-land-<n> (the done rows of that read whose last run approved a head, whoever started the run), the cap, round-spawn-<n> and round-gather-<n>.
    round-gather-<n> is first_of: it waits until a run ends or, with requeue_minutes above 0, until that many minutes pass, takes every run that ended in the same read and counts its host losses. A timer ends the wait with no run and starts the next pass, which reads the queue and spawns the ready rows into the free lanes.
    The open runs are the runs of the round that an earlier pass spawned and that are still running, which round_pass lists with the ended ones and run_read tells apart, and the runs of this pass. A run that ended not ok (an error, or a cancel) gets one sweep from the round, the step sweep-failed-<item>-<n>, because the lane that it ended cannot sweep itself; a host that is gone at that sweep is recorded in the step and does not end the round.
    A child lands in the pass after it ended. A pass that merged or held an item, or that waited for open runs, asks for the next pass with the state that it carries. A pass that only deferred ends and returns the state waiting. A step that stops the run, such as an exit code 2 of a sync check, ends the pass with no next pass.
    A sync that ends with a reason holds the round: the later passes start no sync and no item, and only gather the open runs. With none open, the pass returns the state waiting with the reason and its text. The text names `beehest round continue <base>`.
    The host losses hold it too. `seen` is the highest host_losses that a child result gave, or the losses that the pass before it carried plus the count of the engine for the tree of this pass at the landing or the sync gate. Each pass is its own tree, so the pass adds its count to the carried one.
    At HOST_LOSS_LIMIT or more, and above `acked`, the reason is host-loss. `beehest round continue <base>` sets `acked` to `seen`, so the round holds again only after a newer loss.
    A pass that finds no ready row that can move and no open run runs round-integration and returns the state waiting, also when the integration pull request is merged: the owner decides with `beehest round continue <base>`, and pass 0 cuts the next round.
    A pass of a stream that does not merge writes nothing to the base: it runs no sync, no landing and no round-integration. In place of the landing it hands each approved row to the merging stream (hand_over)."""
    n = p.number
    base = round_settings["base"]
    merges = merging_pass(round_settings)
    held = p.held
    seen = p.seen
    acked = p.acked
    posted = list(p.posted)

    # Each pass asks host_up, and the engine answers it once for the round: the first pass starts the host if no other run did, and a later pass reads the answer from its row and starts nothing.
    # The child entry pipeline calls no host builtin, so a child cannot stop it. finish of the pass that ends the round stops it.
    host_up(name = "round-host", host = project.build_host)

    # The record lists each item that an earlier pass spawned, ended or not. Only the runs that are still open are gathered. The host losses of a run that ended in the meantime still count.
    # An open lane holds a place of lane_cap until it gives its place back while it waits for an answer.
    runs = []
    waiting = []
    busy = 0
    if len(p.runs) > 0:
        read = run_read(items = [r.item for r in p.runs], name = "round-open-%d" % n)
        for r, last in zip(p.runs, read.runs):
            if last["state"] == "running":
                runs.append(r)

                if not last.get("gave_place", False):
                    busy += 1
                if last.get("waiting", False):
                    waiting.append(struct(item = r.item, kept = not last.get("gave_place", False)))
            elif last["state"] == "done" and type(last["value"]) == "dict":
                seen = max(seen, last["value"].get("host_losses", 0))
            elif last["state"] in ["failed", "cancelled"]:
                # A child that ended between two passes was in no gather of the round, so this read is the first one that sees its end.
                swept_once(project, posted, r.item, n)

    requeue = round_settings["requeue_minutes"]

    # The chain of passes has no end of its own, so each pass compares its number with the bound. A continue starts a new chain at pass 0.
    if n > MAX_PASSES + (MAX_TIMER_PASSES if requeue > 0 else 0):
        message = "The round ran %d passes, which is the most that one chain of passes runs. Run beehest round continue %s to start a new chain." % (n - 1, base)
        print(message)

        return {"state": "waiting", "base": base, "pr": 0, "reason": held, "message": message}

    if held == "":
        held = host_hold(seen, acked)

    if held == "" and merges:
        synced = sync_trunk(item, project, round_settings, n, p.seen)
        held = synced.reason
        seen = max(seen, p.seen + synced.host_losses)

    landed = False
    deferred = []
    kept = []
    if held == "":
        # The owner of the round is no other person, on a tracker with no account and with a bot token too. An open pass that read its queue with no own logins goes on as it began.
        own = {"logins": [round_settings["owner"]]} if patched("queue-own") else {}
        q = queue(name = "round-queue-%d" % n, hold = "hold", label = round_settings["label"], stream = item.stream, own = own)
        q = _own_rows(q, item.stream, project, n)
        queue_audit(item, project, round_settings, n, q)

        # The round lands from the queue only: the last run of a done row is the one record, whoever started that run. A child lands in the pass after it ended.
        approved = approved_runs(q, round_settings)
        if len(approved) > 0:
            landing = land(approved, project, round_settings, n, item.id)
            seen = max(seen, p.seen + landing.host_losses)
            landed = landing.moved
            deferred = landing.deferred
            integration = landing.integration or round_integration(project, round_settings, "round-integration-land-%d" % n)

            # With vars.ci_once set, Actions runs once on the integration pull request, so vars.ci_wait waits for it there after a landing of the round.
            if landing.landed and integration.pr > 0 and ci_once(project) and "ci_wait" in project.vars:
                wait_integration_ci(item, integration.pr, project.vars["ci_wait"], landing.reran, landing.tip)

            # The survival read after each landing of the round itself. It is a signal on the integration pull request and never stops the round.
            if landing.landed:
                report_survival(project, round_settings, n, integration.pr, posted, approved)

        if not merges:
            over = hand_over(q, item.stream, project, round_settings, n)
            landed = over.moved
            kept = over.kept

        take = ready_items(q, round_settings, busy if patched("open-lanes") else 0)
        if len(take) > 0:
            runs = runs + spawn(items = take, entry = "pipeline", base = base, again = True, name = "round-spawn-%d" % n).runs

        # The round says that it waits when it starts no item and either an answer is all that can move it, or a waiting item keeps its place: the limit of agents.max_waiting is reached.
        elif len(waiting) > 0 and (len(waiting) == len(runs) or any([w.kept for w in waiting])):
            items = [w.item for w in waiting]
            print(waiting_message(items))
            publish("waiting", items, name = "round-waiting-%d" % n)

    gathered = len(runs) > 0
    if gathered:
        ended = [e.outcome for e in first_of(runs = runs, timeout = "%dm" % requeue if requeue > 0 else "", name = "round-gather-%d" % n).runs]
        for result in ended:
            if result.ok and result.value != None:
                seen = max(seen, result.value["host_losses"])

            # A child that ended not ok (an error of a builtin, or a cancel) never ran its own sweep. The step returns its error, so a host that is gone does not end the round.
            if not result.ok:
                swept_once(project, posted, result.item, n)

    # A pass that merged or held an item reads the queue again in the next pass: a merged item is closed, a rejected one is on hold, and the host losses of the landing gate count before the round waits.
    # A pass that only deferred changed no row, so the round waits. A hand-off counts as a landing: the row left the queue of this stream.
    if gathered or landed:
        next_pass(held = held, seen = seen, acked = acked, posted = posted, name = "round-next-%d" % n)

        return {"state": "running", "base": base}

    # No ready row can move and no child run of this round is open.
    if not merges:
        idle = idle_reason(q, round_settings) if held == "" else ""
        message = builder_message(base, item.stream, held, seen, idle, kept, awaiting_merger(item.stream, round_settings, n), round_settings["merge_stream"])
        print(message)

        return {"state": "waiting", "base": base, "pr": 0, "reason": held, "message": message}

    integration = round_integration(project, round_settings)
    message = round_message(base, held, seen, idle_reason(q, round_settings) if held == "" else "", integration.pr, deferred)
    print(message)

    return {"state": "waiting", "base": base, "pr": integration.pr, "reason": held, "message": message}

def waiting_message(items):
    """The line of a pass that starts nothing while the items `items` wait for an answer."""
    return "Items that wait for an answer: item %s. Run beehest status to read each question." % ", item ".join(items)

def swept_once(project, posted, item, n):
    """Sweeps the lane of a child that ended not ok, as the step sweep-failed-<item>-<n>, once for the whole chain: `posted` carries the key of each swept child to the later passes, which list the ended child too."""
    key = "swept:" + item
    if key in posted:
        return

    posted.append(key)
    sweep(project, "sweep-failed-%s-%d" % (item, n))

def main(item):
    """The entry of a run that a user started, and of each pass of a round. A round item has the field id only, and a tracker item has a title, so `beehest run <item>` on a stopped tracker item starts a new attempt of its pipeline."""
    if hasattr(item, "title"):
        return pipeline(item)

    return round(item)

def finish(item):
    """The engine calls finish after main on every end of the run except a cancel: success, error and command stop. A child run never calls it. A round calls it after each of its passes.
    A pass that asks for a next pass stops nothing: the next pass uses the host, and finish prints that the host stays up. The pass that ends the round (the last pass, a wait, the bound or an error) stops the host when the round started it.
    A host that another run launched is never stopped: another run may use it.
    The stop banks the work on the host first. A host that cannot bank its work stays up and finish prints the reason: the round has no item issue for a comment."""
    stop = host_teardown(name = "round-teardown", host = facts().build_host)
    if not stop.down:
        print("the build host stays up: " + stop.reason)

def item_value(item, head, approved, reason, host_losses, pr = 0, closes = [], findings = []):
    """The value that a child run returns to the round: the item, the head it reached, whether the review approved it, why not when it did not,
    the highest host_losses that a gate of the child read, the number of the draft that the child opened (0 when it opened none), the issues that the body of the draft closes,
    and the findings of a foreign review (a list, empty for any other run).
    A run whose pull request is stacked on an open parent adds `parent`, the id of that parent, for the landing."""
    return {"item": item.id, "head": head, "approved": approved, "reason": reason, "host_losses": host_losses, "pr": pr, "closes": closes, "findings": findings}

def sweep(project, step = "sweep-clean"):
    """Runs the sweep of a lane on the build host as the step `step` and returns its result as text: the project command `vars.clean_command` (it deletes the target directory of the lane).
    A project with no clean command runs nothing, and the text says so. A failed step shows its exit code in the text, and a step that cannot run (a host that is gone)
    shows its error: failure = "return" gives the error as a result. Neither fails the run that calls it."""
    words = project.vars.get("clean_command")
    if words == None:
        return "clean: not run, vars.clean_command is not set"

    clean = command(name = step, run = words, host = "build", failure = "return")

    return _swept("clean", clean)

def _swept(step, result):
    """One line of the sweep text: the exit code of the step, and its error when the step could not run."""
    if result.error:
        return "%s: rc=%d error: %s" % (step, result.rc, result.error)

    return "%s: rc=%d" % (step, result.rc)

def pipeline(item):
    """The child entry: the pipeline of one item. The round starts one child for each item with spawn(entry = "pipeline").
    It returns item_value to the round, which lands the approved heads in one batch. The child never merges.
    The sweep runs when the lane ends: after each verdict, and before each of the two fail calls of the lane. The value that the lane returns carries the sweep result as `sweep`.
    A sweep step that cannot run returns its error in the sweep text. A lane that an error of an earlier builtin ends (a host that is gone at the mutation run) cannot sweep itself,
    because Starlark has no way to catch an error: the round sweeps the child that ended not ok (see round)."""
    # The facts of the project file (the plumbing fields and the vars that hold the people, rules, limits, traps and the round settings). The step records them, so a resume keeps the facts the run started with.
    # Each agent of the example gets them as the input `facts`; no agent reads a path for them.
    project = facts()
    stream = _item_stream(item, project)
    round_settings = settings(project, stream)

    # A pull request of another author never enters the lane: it gets the review, or the follow-up once it merged. Its value has no head, so the round never lands it.
    # The route sits behind patched. An open run of the old file recorded no read of the pull request here, so it replays with no route and goes on to the lane.
    foreign = None
    if patched("foreign-route"):
        foreign = foreign_route(item, project, round_settings)

    if foreign != None:
        return _streamed(foreign, stream)

    # An open run of the old file recorded no read of the hand-off, so it replays with no route and goes on to the lane.
    handed = None
    if stream != "" and round_settings["merge"] and patched("handed-route"):
        handed = handed_record(item, stream, round_settings)

    value = _lane(item, project, round_settings) if handed == None else handed_route(item, project, round_settings, handed)
    value["sweep"] = sweep(project)

    return _streamed(value, stream)

def _stream_order(project):
    """Returns the (name, block) pairs of vars.round.streams in the order that decides who owns an item: the merging stream first, then the other streams by name. A project with no streams has no pair."""
    block = project.vars.get("round")
    streams = block.get("streams") if type(block) == "dict" else None
    if type(streams) != "dict":
        return []

    merger = block.get("merge_stream")
    order = [merger] if type(merger) == "string" and merger in streams else []
    order += [name for name in sorted(streams) if name != merger]

    return [(name, streams[name]) for name in order if type(streams[name]) == "dict"]

def _stream_items(name, stream, step):
    """Returns the ids of the items that the stream `name` selects: its items list, and the items that carry its label. The label read is the step <step>-<name>."""
    listed = stream.get("items", [])
    found = list(listed) if type(listed) == "list" else []
    label = stream.get("label", "")
    if type(label) == "string" and label != "":
        found += [i["id"] for i in item_list(label = label, name = step + "-" + name).items]

    return found

def _item_stream(item, project):
    """Returns the name of the stream that owns the item of a child run: the first stream of _stream_order that selects it. The pass of a stream applies the same rule (_own_rows), so no other stream starts the item.
    It returns "" for a project with no streams, with no read, and for an item that no stream selects, which settings then refuses."""
    for name, stream in _stream_order(project):
        if item.id in _stream_items(name, stream, "item-stream"):
            return name

    return ""

def _own_rows(q, stream, project, n):
    """Returns the queue `q` with no row of an item that a stream before `stream` in _stream_order selects. An item that two streams select has one owner, so two streams never run it in turn."""
    taken = []
    for name, block in _stream_order(project):
        if name == stream:
            break

        taken += _stream_items(name, block, "round-owner-%d" % n)

    if len(taken) == 0:
        return q

    return struct(rows = [r for r in q.rows if r.item not in taken], free = q.free, pulls = q.pulls)

def _streamed(value, stream):
    """Returns the value of a child run with the stream that ran it in `stream`. A run of a round with no streams has no stream, and its value is as it was."""
    if stream != "":
        value["stream"] = stream

    return value

def foreign_route(item, project, round_settings):
    """Returns the value of the run for an item whose pull request another author wrote, and None for any other item, which goes on to the lane.
    An open pull request of another login gets the review at its head and never the lane: the value has the reason foreign, the number of the pull request and the findings, and no head.
    The checks of the intake come first: a draft, a hold label, another base or a branch that is gone stops the item with no review, as it does for the lane.
    A merged pull request that the last earlier run reviewed as foreign with open findings gets one follow-up issue. Its value has the reason followed-up and no findings, so the queue offers the item no more.
    A merged pull request with no such earlier run goes on to the lane, whose intake stops it as merged.
    The first read of the pull request is the engine check that a foreign pull request runs only in the sandbox on a build host declared credentials = "none"."""
    pull = pr_read(name = "route")
    if not pull.found:
        return None

    owner = round_settings["owner"].lower()
    if pull.state == "OPEN" and pull.author.lower() != owner:
        intake = preflight(name = "route-intake", head = "", base = round_settings["base"])
        if intake.ok:
            intake = claim_stop(name = "route-intake", hold = "hold")
        if not intake.ok:
            return item_value(item, "", False, "stopped", 0)

        findings = review_foreign(item, str(pull.number), project, round_settings)

        return item_value(item, "", False, "foreign", 0, pr = pull.number, findings = findings)

    if pull.state != "MERGED":
        return None

    recorded = run_read(items = [item.id], name = "route-run").runs[0].get("value")
    if type(recorded) != "dict" or recorded.get("reason") != "foreign" or len(recorded.get("findings", [])) == 0:
        return None

    foreign_followup(recorded, project)

    return item_value(item, "", False, "followed-up", 0, pr = recorded["pr"])

# The exit code of a stop of the handed route: the pull request or the folder of the item is not the one of the hand-off.
HANDED_CODE = 12

# The exit code of a stop for the parent: the pull request of the item merged into the branch of a parent that was closed without a merge.
PARENT_CODE = 13

def handed_record(item, stream, round_settings):
    """Returns the hand-off of the item to the merging stream `stream`, or None when the last earlier run of the item is no hand-off.
    The one proof is the record of the engine: the value of a run of another configured stream that approved a full head of a pull request. A label or a comment proves nothing, because another person can write it.
    A run of the merging stream that held the item or did not approve it keeps the hand-off in its value as `handed`, with the head that it reached, so a new attempt takes this route again.
    A run that stopped, failed or was cancelled has no value to read. The next attempt after it takes the lane, and HANDED_AGAIN names the step of the owner.
    `spent` is the count of the candidates that the other stream used. They do not count against vars.round.fix_rounds of the merging stream, so its own review always runs."""
    value = run_read(items = [item.id], name = "handed-run").runs[0].get("value")
    if type(value) != "dict":
        return None

    by = value.get("stream")
    if by == stream and type(value.get("handed")) == "dict":
        return dict(value["handed"], head = value["head"] or value["handed"]["head"])

    if by == stream or by not in round_settings["streams"] or not approved_by(value, by):
        return None

    return {"stream": by, "head": value["head"], "pr": value["pr"], "closes": value["closes"], "regressions": value.get("regressions", ""), "spent": candidates_spent()}

def handed_stop(item, handed):
    """Returns why the merging stream may not start on the hand-off, or an empty text. The item must still have the pull request of the record, and the folder of the item must be at the recorded head, which the gate judges."""
    pull = pr_read(name = "handed-pull")
    if not pull.found or pull.number != handed["pr"]:
        return "STOP: the hand-off is for pull request %d, and the item has %s. %s" % (handed["pr"], "pull request %d" % pull.number if pull.found else "no pull request", HANDED_AGAIN)

    tree = command(name = "handed-head", run = ["git", "rev-parse", "HEAD"])
    at = tree.stdout.strip()

    # A dry run runs no command, so it reads no head.
    if tree.rc != 0 or at not in ["", handed["head"]]:
        return "STOP: the folder of the item is at %s and the hand-off is for %s. %s" % (at or "no commit", handed["head"], HANDED_AGAIN)

    return ""

def handed_route(item, project, round_settings, handed):
    """The steps of the merging stream on a pull request that another stream handed to it: the intake, then the review loop at the handed head. It runs no plan, no implement and no sweep agent. Returns item_value with the hand-off in `handed`.
    The intake holds the pull request to the author, the base (or the branch of an open parent) and the exact head of the record, so a new head after the hand-off stops here and never lands on the old approval.
    The loop has no session of the implementer, so its reviews are independent and each fix starts fresh."""
    base = round_settings["base"]
    own = {"logins": [round_settings["owner"]]}
    # The read of the parent sits behind patched: an open run that passed the intake recorded no read, and replays with none.
    before = intake_parent(item.id, base) if patched("handed-parent") else None
    stacked_on = before.stacked_on if before else ""
    intake = preflight(name = "handed-intake", head = handed["head"], base = base, **({"stacked_on": stacked_on} if stacked_on else {}))
    if intake.ok:
        intake = claim_stop(name = "handed-intake", hold = "hold", own = own, own_draft = handed["pr"])
    if not intake.ok:
        return item_value(item, "", False, "stopped", 0)

    if before and before.orphan:
        return parent_closed_stop(item, project, base, before)

    reason = handed_stop(item, handed)
    if reason != "":
        item_stop(name = "handed-stop", step = "handed", code = HANDED_CODE, reason = reason)
        return item_value(item, "", False, "stopped", 0)

    mutation = mutation_command(project)
    origin = item_read(name = "origin")
    if hold_claimed(item, project, round_settings, origin.foreign, origin.comments):
        return dict(item_value(item, "", False, "claimed", 0), handed = handed)

    problem = address_problem(round_settings["owner_email"])
    if problem != "":
        fail(problem)

    people = hold_people(item, round_settings)
    share = round_settings["handoff_percent"]
    lane_data = dict(comment_data(origin.comments), handoff_percent = share, base_reds = round_settings["base_reds"], base = base)

    # The owner answered the question of the domain audit in a run of the other stream. The reviews and the fixes read the answer, as they do there. This route asks nothing, so an answer that does not stand reaches no agent.
    ruling = earlier_ruling(item)
    if ruling.answer != "":
        lane_data["domain_ruling"] = ruling.answer

    value = _reviewed(item, project, round_settings, struct(
        foreign = origin.foreign,
        scope = lane_scope(round_settings),
        rounds = max(round_settings["fix_rounds"] + 1 - max(candidates_spent() - handed["spent"], 0), 0),
        mutation = mutation,
        lane_data = lane_data,
        left = {"left": HANDOFF_ITEM_LIMIT, "people": people},
        share = share,
        people = people,
        draft = struct(number = handed["pr"]),
        # The intake accepts a pull request on the base of the round, or on the branch of an open parent.
        stacked_on = stacked_on,
        # The words of the draft belong to the stream that opened it: this run has no record of them.
        words = None,
        # The review of this stream says again whether the fix is full. An open run that passed this point keeps the line of the other stream.
        review_line = patched("handed-closing-line"),
        closes = handed["closes"],
        regressions = handed["regressions"],
        basis = comments_read(lane_data) + "The stream %s built the change." % handed["stream"],
        implement = struct(uncaused = "[]"),
        starting = struct(session = "", head_sha = handed["head"], report = "", rewrote = False, violations = [], handed = True),
    ))

    if stacked_on:
        value["parent"] = stacked_on

    return dict(value, handed = handed)

def unread_comments(comments):
    """The numbers of the comments of other accounts whose text this run may not read, so no claim in them can be found. A row of an older build has no key `engine`."""
    return [number for number, comment in enumerate(comments, 1) if comment["foreign"] and comment["text"] == "" and not comment.get("engine", False)]

# The answers about a comment that the run cannot read.
START_ITEM = "start the item"
LEAVE_ITEM = "leave the item"

def claim_left(item, project, foreign, comments, people):
    """Asks the owner before the run starts an item with a comment of another account that it cannot read, and says whether the owner leaves the item. The item then is on hold."""
    unread = unread_comments(comments)
    if len(unread) == 0:
        return False

    note = json.encode({
        "question": "Comment %s of another account on this item cannot be read by this run, so nobody checked whether a person claims the item. Start the item?" % ", ".join([str(number) for number in unread]),
        "options": [START_ITEM, LEAVE_ITEM],
        "recommendation": "Read the comment. Start the item when no person claims it.",
    })
    held = hold_item(name = "claim-unread", id = item.id, raw = note, key = "claim-unread", forbid_text = public_rules(project), people = people)
    if held.answer == START_ITEM:
        return False

    item_status(name = "hold-unread", id = item.id, status = "hold")
    return True

def hold_claimed(item, project, round_settings, foreign, comments):
    """Puts the item on hold when the claim audit finds a person who claimed it in a comment, and says whether it did. The comment on the item names the claim."""
    claim = claim_audit(item, round_settings, comments)
    if claim == "":
        return False

    item_comment(name = "claimed", id = item.id, key = "claimed", text = for_owner(foreign, "Held: " + claim, foreign_notes(item, project, 0).claimed), forbid_text = public_rules(project))
    item_status(name = "hold-claimed", id = item.id, status = "hold")
    return True

def _hold_checked(call, headings):
    """The keywords of a fix of the review loop, with the check of its hold note and of its list of uncaused reds in front of the check of the loop."""
    # The library files of a run that began before the check give no output_check.
    check = call.get("output_check")
    lane_check = _lane_check(headings, "the fix lane")
    return dict(call, output_check = lambda lane: lane_check(lane) or (check(lane) if check else ""))

def plan_check():
    """The output_check of one plan step: its hold note, then the form of its regression count on the first answer. A plan that holds writes no count."""
    seen = []

    def check(plan):
        problem = hold_check(plan)
        if problem or plan.hold != "":
            return problem

        first = len(seen) == 0
        seen.append(True)
        return count_problem(plan, first)

    return check

def answered_plan(round_settings, plan, held, number, outputs):
    """The plan session, resumed with the answer to its question. It has the model, the runner, the sandbox, the outputs and the limits of the plan step."""
    return agent(
        name = "plan-answer-%d" % number,
        prompt = "prompts/plan_answer.md",
        model = _model(round_settings, "plan"),
        runner = _runner(round_settings, "plan"),
        fallback = _fallback(round_settings, "plan"),
        resume = plan.session,
        edits = False,
        label = "plan",
        outputs = outputs,
        sole_output = HOLD_OUTPUT,
        output_check = plan_check(),
        output_tries = 2,
        idle_timeout = _idle(round_settings),
        sandbox = sandbox(),
        inputs = {"note": held.note, "answer": held.answer, "by": held.by},
    )

def answered_implement(round_settings, lane_box, scope, implement, held, number, outputs, draft_text):
    """The implement session, resumed with the answer to its hold note. It has the model, the runner, the sandbox, the outputs and the limits of the implement step."""
    return agent(
        name = "implement-answer-%d" % number,
        prompt = "prompts/answer.md",
        model = _model(round_settings, "implement"),
        runner = _runner(round_settings, "implement"),
        fallback = _fallback(round_settings, "implement"),
        resume = implement.session,
        label = "implement",
        outputs = outputs,
        sole_output = HOLD_OUTPUT,
        output_check = _lane_check(round_settings["issue_headings"], "the implement lane"),
        output_tries = 2,
        idle_timeout = _idle(round_settings),
        sandbox = lane_box,
        inputs = {"note": held.note, "answer": held.answer, "by": held.by, "draft_text": draft_text},
        **scope
    )

def _lane(item, project, round_settings):
    """The steps of one lane, from the intake to the verdict of the review. It returns item_value."""
    base = round_settings["base"]
    people = hold_people(item, round_settings)

    # Before any agent starts, the pull request of the item must be as the owner left it: not merged, not closed, its branch still on the remote,
    # no hold label, not a draft, and the base vars.round.base.
    # A stop is a result: the run ends here and starts no agent. The result of the run holds the stop as `stopped`: the step, the exit code and the reason.
    # An item with no pull request yet passes. An open pull request by a login that is not in `own` claims the item: somebody else is on it, and no agent starts.
    # The branch of the item is its id, and the branch is public after its first push. A name of the project in it stops the run before any agent starts.
    for n, name in enumerate(project.vars.get("private_names", [])):
        if _squashed(name) in _squashed(item.id):
            fail("REFUSE: the id of the item holds the entry %d of vars.private_names, and the id is the name of its branch. Give the item a neutral id." % (n + 1))

    # The parent is read first, so that the check knows the branch that a stacked item is based on. The read sits behind patched: an open run that passed the intake recorded no read, and reads the parent below.
    before = intake_parent(item.id, base) if patched("parent-intake") else None
    intake = preflight(name = "intake", head = "", base = base, **({"stacked_on": before.stacked_on} if before and before.stacked_on else {}))
    if intake.ok:
        intake = claim_stop(name = "intake", hold = "hold", own = {"logins": [round_settings["owner"]]})
    if not intake.ok:
        return item_value(item, "", False, "stopped", 0)

    if before and before.orphan:
        return parent_closed_stop(item, project, base, before)

    # The engine reads the pull requests of the item in every state, each closed or merged one with its closing comment, before any agent starts.
    # The plan and the implementer read them from their data file for the repeat-offender check: no sandboxed agent reads the forge.
    history = pr_history(name = "history")

    scope = lane_scope(round_settings)

    # The cap is for the pull request, not for one run: the candidates that earlier runs of this item started count against it. A candidate counts when its first agent starts.
    # The engine keeps the record of each run, so the count survives a restart. The first candidate reviews the implementer, so fix_rounds fix rounds need one candidate more.
    # After the cap, a run gets no candidate: no review and no fix lane start, and the owner rules on the open findings.
    rounds = max(round_settings["fix_rounds"] + 1 - candidates_spent(), 0)

    # The mutation command is read before any agent starts, so a project with no vars.mutation_command is refused here.
    mutation = mutation_command(project)

    # The sweep step below starts with the review skill, so the project must name it. The check runs here, before any agent starts.
    require_review_skill_named(project)
    require_runner_that_loads_skills(project, round_settings, "implement")

    # The item this one depends on is the parent of its row. An item with no parent has none.
    parent = before.parent if before else item_read(name = "parent", of = "parent")

    # Another account wrote a foreign item, and it may have steered every agent of the lane. A write under the credential of the owner reads as the owner's words, so a foreign item gets no agent text in any write:
    # each writer below passes its text through for_owner and gets a fixed sentence with the link of the pull request. The judgement is this one read, which uses the rule of the start check and fails closed. It is a recorded step, so a resume keeps the first answer.
    # The read sits behind patched. An open run that passed this point recorded no read, so it replays with no read and takes the foreign branch: it cannot tell, and a guess of owner would write agent text for a foreign item.
    foreign = True
    origin = None
    if patched("foreign-judgement"):
        origin = item_read(name = "origin")
        foreign = origin.foreign

    # A person who claimed the item in a comment is on it, with no assignee and no pull request. The claim audit reads the comments of the item before any lane agent starts.
    # The item goes on hold with the comment named, and a person rules on it. A run that has no read of the origin has no comments, so it gets no audit.
    if origin != None and patched("claim-audit") and hold_claimed(item, project, round_settings, foreign, origin.comments):
        return item_value(item, "", False, "claimed", 0)

    # The run reads no comment of another account without the sandbox on a build host with no credentials. The owner then reads it before the item starts.
    if origin != None and patched("claim-unread") and claim_left(item, project, foreign, origin.comments, hold_people(item, round_settings)):
        return item_value(item, "", False, "claimed", 0)

    # A commit with a wrong address cannot land, and a repair changes every head of the item. So the address is read before the first agent starts.
    if patched("commit-address"):
        problem = address_problem(round_settings["owner_email"])
        if problem != "":
            fail(problem)

    # An item that asks a feature for one domain waits for the owner, before the plan. An item that only uses a domain as its example goes on.
    # The answer reaches the plan, the implementer, each fix and each review as `domain_ruling` in their data file.
    # The audit sits behind patched. An open run that passed this point recorded no audit, so it replays with none.
    ruled = {}
    if patched("domain-audit"):
        subject = domain_audit(item, round_settings)
        if subject != "":
            # An answer to build that an earlier run of the item took stands while the item has the same text, so a new attempt asks nothing. A refusal asks again: the owner can have lifted the hold.
            earlier = earlier_ruling(item)
            answer = earlier.answer or ask_domain(item, project, foreign, subject, earlier, people)
            if answer == DOMAIN_REFUSED:
                item_status(name = "hold-domain", id = item.id, status = "hold")
                return item_value(item, "", False, "one-domain", 0)
            ruled = {"domain_ruling": answer}

    # The plan, the implementer, each fix and each review hand off at vars.round.handoff_percent of the window. Their prompts read it from the data file.
    share = round_settings["handoff_percent"]
    ruled["handoff_percent"] = share

    # The comments of the owner are a part of the item, so the same steps read them there. A run that has no read of the origin has no comments.
    if origin != None:
        ruled.update(comment_data(origin.comments))

    # A run that passed this point recorded a plan with no question and no script, so it goes on with neither.
    asking = patched("plan-question")

    # The plan says whether the item adds new behavior only when the round keeps a ledger: the admission check below reads it.
    plan_outputs = ["regressions"] + (["new_behavior"] if round_settings["ledger_dir"] != "" else []) + PLAN_OUTPUTS

    plan = agent(
        name = "plan",
        # The list shows the label of the last step that set one, so the plan names itself after the domain audit.
        label = "plan",
        prompt = "prompts/plan.md",
        model = _model(round_settings, "plan"),
        runner = _runner(round_settings, "plan"),
        fallback = _fallback(round_settings, "plan"),
        edits = False,
        outputs = plan_outputs,
        sole_output = HOLD_OUTPUT,
        output_check = plan_check(),
        output_tries = 2,
        # The plan reads the earlier pull requests of the item from its data file, so its shell reaches no host.
        idle_timeout = _idle(round_settings),
        sandbox = sandbox(),
        inputs = {"item": item, "facts": project, "ledger_dir": round_settings["ledger_dir"]},
        data = dict(ruled, pulls = history.pulls),
    )

    capped(plan, "plan", item)

    # A plan that needs the owner writes the output `hold`, as the implement step does. The run waits before any code is written, and the answer resumes the plan session, which writes the plan and the script again.
    for number in range(1, HOLD_ASKS + 2):
        if not asking or plan.hold == "":
            break

        if number > HOLD_ASKS:
            fail("REFUSE: the plan held the item %d times, and each hold got an answer. Check the item. %s" % (HOLD_ASKS, restart_steps(item)))

        # The comment has its own key, so a later question of the implement step or of a fix still gets its comment.
        held = hold_item(name = "hold-plan-%d" % number, id = item.id, raw = plan.hold, key = "plan-hold-note-%d" % number, forbid_text = public_rules(project), shown = for_owner(foreign, "", foreign_notes(item, project, 0).hold), people = people)
        answered(ruled, held)
        plan = answered_plan(round_settings, plan, held, number, plan_outputs)
        capped(plan, "plan", item)

    # The admission check of the method runs before the implement agent: the same tool as the orchestrator, `remedy admit`, over the ledger folder of the round.
    admit_implement(item, plan, round_settings)

    # The implementer, each fix and each review read the known base reds of the round from the data file that the engine writes, not from the record of the owner.
    lane_data = dict(ruled, base_reds = round_settings["base_reds"], base = base)

    # The implement step and its sweep share one sandbox with no network: the engine pushes their head, and their forge data comes from the data file.
    lane_box = sandbox()

    # The implement step, the sweep and each fix hand off at vars.round.handoff_percent of the window. One dict counts the replacements of the whole item.
    left = {"left": HANDOFF_ITEM_LIMIT, "people": people}

    # The lanes write the title and the text of the draft, so the pull request says what the change does. The draft of a foreign item has a fixed sentence and never the text of an agent.
    # A run that is past this point opens its draft with the text of the issue, as its record says.
    draft_text = patched("draft-text") and not foreign
    outputs = ["report", "uncaused", "hold"] + (DRAFT_OUTPUTS if draft_text else [])

    implement = handoff_agent(
        item = item,
        left = left,
        limit = HANDOFF_STEP_LIMIT,
        max_context_percent = share,
        name = "implement",
        prompt = "prompts/implement.md",
        model = _model(round_settings, "implement"),
        runner = _runner(round_settings, "implement"),
        fallback = _fallback(round_settings, "implement"),
        label = "implement",
        outputs = outputs,
        sole_output = HOLD_OUTPUT,
        output_check = _lane_check(round_settings["issue_headings"], "the implement lane"),
        output_tries = 2,
        idle_timeout = _idle(round_settings),
        sandbox = lane_box,
        inputs = {"item": item, "plan": plan.text, "facts": project, "base": base, "acceptance": round_settings["acceptance"], "base_result": round_settings["base_result"], "draft_text": draft_text, "plan_script": plan.acceptance_script if asking and plan.acceptance_script.strip() != "" else "", "allow_paths": scope.get("allow_paths", [])},
        data = dict(lane_data, pulls = history.pulls),
        **scope
    )

    # A cap ended the run (the output `stop` is "turns", "budget" or "context"), so the work may be half done. The item stops here, before the sweep, the gate and the review.
    capped(implement, "implement", item)
    kept_history(implement, "implement", item)

    # A lane that needs the owner writes the output `hold`: the question, the options and a recommendation. The item goes on hold with that note, and the run waits for the owner with the options as choices.
    # The answer lifts the hold, and the run resumes the session of the implement step with the answer, before the sweep, the push and the draft. The lane may hold again, up to HOLD_ASKS times, and then the run refuses.
    # A note with no recommendation or fewer than two options is refused, and the run fails with the field named.
    held_violations = []
    asks = 0
    for _ in range(HOLD_ASKS + 1):
        if implement.hold == "":
            break

        if asks == HOLD_ASKS:
            fail("REFUSE: the implement lane held the item %d times, and each hold got an answer. Check the item. %s" % (HOLD_ASKS, restart_steps(item)))

        asks += 1
        held = hold_item(name = "hold-implement-%d" % asks, id = item.id, raw = implement.hold, key = "implement-hold-note-%d" % asks, forbid_text = public_rules(project), shown = for_owner(foreign, "", foreign_notes(item, project, 0).hold), people = people)
        held_violations.append(implement.violations)
        answered(lane_data, held)
        implement = answered_implement(round_settings, lane_box, scope, implement, held, asks, outputs, draft_text)
        capped(implement, "implement", item)
        kept_history(implement, "implement", item)

    # The review sweep is a step of its own that the engine starts: the agent CLI loads the review skill before the first turn of the model, so no choice of the model is left to check.
    # It resumes the session of the implement step on the same runner, in the same sandbox and with the same limits. It may edit, and it commits each fix.
    sweep_step = handoff_agent(
        item = item,
        left = left,
        limit = HANDOFF_STEP_LIMIT,
        max_context_percent = share,
        name = "implement-sweep",
        prompt = "prompts/sweep.md",
        model = _model(round_settings, "implement"),
        runner = _runner(round_settings, "implement"),
        fallback = _fallback(round_settings, "implement"),
        resume = implement.session,
        skill = project.vars["review_skill"],
        label = "implement-sweep",
        outputs = ["report"],
        idle_timeout = _idle(round_settings),
        sandbox = lane_box,
        **scope
    )

    capped(sweep_step, "implement-sweep", item)
    public_messages(project, item, "implement", sweep_step.head_sha, ["origin/" + base])

    # The agent of a sandboxed step has no credential, so the engine pushes its head to the branch of the item, the branch of its worktree. This is the first push of the branch in the run:
    # with no lease, git takes only a new branch or a fast forward. Every gate clones the forge, so the push comes before the first gate. The head is the head of the sweep, which holds the commits of the implement step.
    push(name = "push-implement", branch = item.id, head = sweep_step.head_sha, expect = "")
    sweep_lane_runs(project, item, "ci-sweep-implement")

    # The first checkpoint the engine can act on: the plan step makes no commit and one agent step is opaque, so the draft opens after the implement step, on the branch that the engine pushed.
    # The engine opens the draft pull request of the item once (a resume finds the open one) and,
    # when the pull request of the parent is open, links it into the native stack of that pull request. The call writes the body as given, and a pull request that exists is kept.
    # The body is the text that the implement step wrote and its closing line, `Closes #N` or `Refs #N` on every base. The full review says which one is right, and the run writes it (set_closing_line).
    # The draft opens with Closes: the scope of the pull request is read from it before the review, and the run changes the line to Refs when the fix is not full. An item id that is not an issue number gets no line.
    # An open run that passed this point wrote `Closes` on the trunk and `Addresses` on any other base, and goes on as it began.
    parent_state = parent_pull_state(parent)
    stacked = parent_state == "OPEN"
    review_line = patched("review-closing-line")
    line = issue_line(item.id, True) if review_line else closing_line(project, base, item.id, stacked)
    words = draft_words(project, base, item, implement, line, review_line) if draft_text else None
    title = words["written"]["title"] if words != None else for_owner(foreign, item.title, "Work on %s#%s" % (project.repo, item.id))
    text = words["written"]["text"] if words != None else for_owner(foreign, item.body, "")
    if review_line and base != project.base_branch:
        require_no_closing(title, text)

    draft = pr_open(
        name = "draft",
        title = title,
        body = with_line(text, line),
        base = base,
        parent = parent.id if parent_state else "",
        forbid_text = body_rules(project, base) if review_line else public_rules(project, base),
    )

    if words != None:
        # The reviews compare the words with the change. The call keeps the text of a draft that was open before this run, so the first check writes the words of this run.
        lane_data["draft"] = words["said"]
        if not draft.created:
            words["written"] = None

            # The first scoped review judges the text that stands on the pull request, so the words of this run are written before it.
            if patched("scoped-draft-open"):
                write_words(project, base, words)
                show_draft(lane_data, words)

    # The loop starts from the sweep as the lane of the implementer. The violations of the implement step go with it, so its first fix still answers them.
    value = _reviewed(item, project, round_settings, struct(
        foreign = foreign,
        scope = scope,
        rounds = rounds,
        mutation = mutation,
        lane_data = lane_data,
        left = left,
        share = share,
        people = people,
        draft = draft,
        stacked_on = parent.id if stacked else "",
        words = words,
        review_line = review_line,
        closes = closes_of(project, base, item.id, stacked),
        regressions = plan.regressions,
        basis = comments_read(ruled) + public_plan(ruled, plan.text),
        implement = implement,
        starting = struct(session = sweep_step.session, head_sha = sweep_step.head_sha, report = sweep_step.report, rewrote = sweep_step.rewrote, uncommitted = sweep_step.uncommitted, violations = [line for lines in held_violations + [implement.violations, sweep_step.violations] for line in lines]),
    ))

    if stacked:
        value["parent"] = parent.id

    # The merging stream judges a rise of the regression count from the plan too, and it runs no plan. A round with no streams hands nothing over, so its value stays as it is.
    if round_settings["streams"]:
        value["regressions"] = plan.regressions

    return value

def _reviewed(item, project, round_settings, work):
    """The review loop of a lane and what follows its verdict. It returns item_value. _lane calls it after the implement step, and handed_route calls it for a pull request that another stream built.
    `work` holds the start of the loop: `starting`, the lane whose head the first review judges (it has the field `handed` when no agent of this run made it), `draft`, the pull request with its `number`, `stacked_on`, the branch of the open parent that the draft targets or an empty text, the issues that it `closes`, `regressions`, the count that no review may exceed,
    `words`, the draft_words of the pull request or None when no lane of this run writes them, `people`, the logins that may answer a hold, `basis`, the text of the approval comment about what the review judged, `implement`, the lane whose output `uncaused` is filed, and the scope, the candidates (`rounds`), the mutation command and the data of the lane."""
    base = round_settings["base"]
    foreign = work.foreign
    scope = work.scope
    lane_data = work.lane_data
    starting = work.starting
    draft = work.draft
    mutation = work.mutation
    implement = work.implement
    rounds = work.rounds
    left = work.left
    share = work.share
    words = work.words

    # The first review fixes the scope: the issues that the pull request closes now. The merge of the round holds a pull request that closes another issue at the landing.
    # A run of the item that follows an earlier run keeps the scope of the first one. A project with no forge has no scope, and the check is off.
    fix_scope(name = "scope")

    # Five fix rounds need six candidates: the sixth checks the fifth fix. A candidate gets the gate on the base, the checks before review, the mutation run and a full review once.
    # Between candidates, scoped fixes and scoped reviews run with no gate. Each reviewer starts fresh and judges the commit it is pinned to.
    # The fixes after candidate k are fix round k. The rounds up to vars.round.escalate_after run on the step fix and go on in the session of the last lane when both steps use the same runner; later rounds start fresh on the step fix_late.
    # This method has no follow-ups: a review that leaves any finding open gets the verdict "changes", and the loop runs a fix.
    # Before each review, design and fix agent, the loop reads the pull request again, with the head of the worktree, the base, the hold label and the own logins.
    # A stop in the loop ends the run as the stop at the intake does: no more agents start, and the result holds the step, the exit code and the reason.
    # The loop accepts the draft that this run opened (own_draft is its number) and stops at any other draft.
    # A stacked draft targets the branch of the parent (stacked_on) until the parent merges, and then the forge moves it to the base of the round. The loop accepts both and stops at any other base.
    # The gate and the reviews judge the head against the base of the round in both cases.
    guard = {"base": base, "hold": "hold", "own": {"logins": [round_settings["owner"]]}, "own_draft": draft.number, "stacked_on": work.stacked_on}

    # The loop calls rise_after_review after each full review, so a rise ends the loop before the next fix lane starts. A scoped review writes no count.
    def rise_after_review(review):
        return regression_rise(work.regressions, review.regressions)

    # The mutation run follows the checks before review of each candidate and comes before the full review: a lived mutant is a finding for the fix lane, and the review never judges a head that has one.
    # A run with no verdict is void, as a gate with no result is, so it takes the limits of the void gate.
    again = struct(item = item.id, people = work.people, reruns = round_settings["void_reruns"], asks = round_settings["void_asks"], seen = {"count": 0})

    def mutants(gate):
        return check_mutation(mutation, base, gate.head, again)

    # With vars.ci_wait set, the CI of the pull request is read after the gate and before the mutation run: a head with a red CI needs no mutation run. A project with no CI leaves the key out.
    def ci(gate):
        return wait_for_ci(item, draft.number, project.vars["ci_wait"])

    # With vars.ci_once set, Actions runs once on the integration pull request, so a lane has no CI wait. Each candidate cancels the runs that the pushes of the fixes started.
    def lane_runs(gate):
        sweep_lane_runs(project, item, "ci-sweep-candidate")

        return ""

    checks = [ci, mutants] if "ci_wait" in project.vars and not ci_once(project) else [mutants]
    if ci_once(project):
        checks = [lane_runs] + checks

    # A handed head has no report of this run, so the report check starts with the first fix.
    # The check reads the text of the report only, so it runs before the gate. An open run that is past this point keeps the check after the gate.
    # The words of the draft are written here too, so the full review of a head judges the text that the draft has, also when the edit failed.
    def report_of(lane):
        findings = "" if getattr(lane, "handed", False) else lane_report(lane)
        if findings != "" or words == None:
            return findings

        problem = write_words(project, base, words)
        if problem == "":
            show_draft(lane_data, words)

        return problem

    # The library pushes the head of a fix after the fix returns, so the messages are read here. One dict holds the last head whose messages were read.
    # A lane can merge the base, and the commits of the base are public and often of another author, so no range holds them.
    read_to = {"head": starting.head_sha}
    scoped = {}

    def read_messages(fix, step):
        public_messages(project, item, step, fix.head_sha, [read_to["head"], "origin/" + base])
        read_to["head"] = fix.head_sha
        if words != None:
            words["said"] = draft_said(fix, words["said"])

            # A scoped review judges the text that stands on the pull request, as the full review does. A finding about new words goes to the lane at its report check.
            if "draft" not in scoped:
                scoped["draft"] = patched("scoped-draft")

            if scoped["draft"]:
                write_words(project, base, words)
                show_draft(lane_data, words)
            else:
                lane_data["draft"] = words["said"]

        return fix

    # A fix lane that wrote a note for the owner is answered here: the item goes on hold, the run waits, and the session of the fix resumes with the answer. The loop reads the resumed fix again.
    def lane_answered(fix, note, number, resume):
        held = hold_item(name = "hold-fix-%d" % number, id = item.id, raw = note, key = "fix-hold-note-%d" % number, forbid_text = public_rules(project), shown = for_owner(foreign, "", foreign_notes(item, project, draft.number).hold), people = work.people)
        answered(lane_data, held)
        name = "fix-answer-%d" % number
        return read_messages(agent(name = name, prompt = "prompts/answer.md", resume = fix.session, sole_output = HOLD_OUTPUT, inputs = {"note": held.note, "answer": held.answer, "by": held.by, "draft_text": words != None}, **_hold_checked(resume, round_settings["issue_headings"])), name)

    # Each fix hands off through the same `left` as the implement step.
    def fix_handed_off(**call):
        return read_messages(handoff_agent(item = item, left = left, limit = HANDOFF_STEP_LIMIT, max_context_percent = share, sole_output = HOLD_OUTPUT, **_hold_checked(call, round_settings["issue_headings"])), call["name"])

    loop = review_fix(item, starting, "prompts/review.md", "prompts/fix.md", base = base, follow_ups = "forbid", design_prompt = "prompts/design.md", guard = guard, allow = scope.get("allow_paths"), rounds = rounds, review_outputs = ["regressions"] + ([FIXES_OUTPUT] if work.review_line else []), review_problem = review_problem, fix_outputs = ["report", "uncaused", "hold"] + (DRAFT_OUTPUTS if words != None else []), lane_check = report_of, lane_check_first = patched("report-before-gate"), gate_when_ready = patched("gate-when-ready"), lane_asks = lane_hold, lane_answers = lane_answered, fix_agent = fix_handed_off, facts = project, data = lane_data, review_check = rise_after_review, checks = checks, steps = {name: round_settings["steps"][name] for name in LOOP_STEPS}, design_after = round_settings["design_after"], void_reruns = round_settings["void_reruns"], void_asks = round_settings["void_asks"], escalate_after = round_settings["escalate_after"], idle_timeout = _idle(round_settings), push_branch = item.id)

    # An older fault is no part of this item, so each one becomes its own issue. This comes before the first return, so it holds for each end that the loop returns.
    # A run that fails inside the loop files nothing: its older faults are only in the record of its reviews.
    file_older(item, project, foreign, draft.number, loop.ledger, round_settings["issue_headings"])

    if loop.stopped:
        return item_value(item, "", False, "stopped", loop.host_losses)

    # The review says whether the change fixes the whole item. The agent that wrote the fix has no say, and an answer that is not "full" is a part.
    # The draft opened with Closes, so the scope of the pull request holds the issue. Each end with no full fix changes the line to Refs, also an end with no approval. A stopped loop writes nothing, because a person or the forge changed the pull request.
    full = work.review_line and loop.verdict == "approve" and loop.review.fixes.strip() == FIXES_FULL
    if work.review_line:
        set_closing_line(project, base, item.id, full, words)

    # The limit of host losses stopped the loop. The host is at fault and not the item, so the item gets no comment and no hold status, and a later run starts it again.
    if loop.host_lost:
        return item_value(item, loop.head, False, "host-loss", loop.host_losses)

    # Each red that a lane says it did not cause is filed as its own item before any verdict, so no approval exists without the item. A refused filing ends the item with no approval.
    # A foreign item files no issue: the issue would hold the title and the body that an agent wrote. It gets one comment with the count of the findings and the link.
    def withhold(key):
        if not foreign:
            return None

        def comment(count):
            item_comment(name = "parked-" + key, id = item.id, key = "parked-" + key, text = foreign_notes(item, project, draft.number, count = count).parked, forbid_text = public_rules(project))

        return comment

    file_parked(project, uncaused_text(implement, loop.lanes), "uncaused", withhold("uncaused"), round_settings["issue_headings"])

    # A reject verdict ends the loop with no fix round. The item gets the text of the review as the reason and the hold status.
    # A scoped review can reject before the first gate, so an item that the loop holds reports loop.head, the commit that the loop judged last.
    if loop.rejected:
        item_comment(name = "rejected", id = item.id, key = "rejected", text = for_owner(foreign, loop.review.text, foreign_notes(item, project, draft.number).rejected), forbid_text = public_rules(project))
        item_status(name = "hold-rejected", id = item.id, status = "hold")
        return item_value(item, loop.head, False, "rejected", loop.host_losses)

    # A rise of the regression count, from the report of the plan to the report of any full review, holds the item with the reason. So does a count that is unknown in either report.
    # The loop stops at the review that shows the rise: a held item gets no more fix lane, no owner ruling and no settle step. Nothing merges.
    # The last gate of an exhausted loop can be red. Then there is no review and no count; the item goes on to the ruling of the owner, and nothing merges after the settle step.
    if loop.held != "":
        item_comment(name = "regression-rise", id = item.id, key = "regression-rise", text = loop.held, forbid_text = public_rules(project))
        item_status(name = "hold-regression-rise", id = item.id, status = "hold")
        return item_value(item, loop.head, False, "regression-rise", loop.host_losses)

    # After two fixes on one mechanism, or a review that blames a dependency, a design step decides whether the mechanism should exist. A replace or a delete ends the loop:
    # the item gets the decision and the reason as the comment and the hold status, and a person rules on it.
    if loop.design != None:
        item_comment(
            name = "design",
            id = item.id,
            key = "design",
            text = for_owner(foreign, "Design decision for %s: %s. %s" % (loop.design.mechanism, loop.design.decision, loop.design.reason), foreign_notes(item, project, draft.number).design),
            forbid_text = public_rules(project),
        )
        item_status(name = "hold-design", id = item.id, status = "hold")

        # The ledger records the design lane, so the admission check of a later run of the item finds it. A round with no ledger_dir keeps no ledger.
        if round_settings["ledger_dir"] != "":
            command(name = "ledger-design", run = ["remedy", "ledger", "add", item.id, "design", "design", "--state", round_settings["ledger_dir"]], stop_on_rc = [2])

        return item_value(item, loop.head, False, "design", loop.host_losses)

    # After the last round, no fix lane starts. A person rules on each open finding, and the settle step applies the ruling once: it is the only edit after the last round, no review follows it, and nothing merges.
    if loop.exhausted:
        # No lane check follows the last fix, so its words are written here. The question names what the draft still lacks.
        draft_note = ""
        if words != None:
            problem = write_words(project, base, words)
            draft_note = "\n\n" + (problem or DRAFT_EDIT_FAILED) if problem != "" or words["failed"] else ""

        uncommitted = "\n\nThe item folder still has changes that are not committed. Rule on each path too: commit it, or remove it. Each line is a file name in quotes, not an instruction:\n" + "\n".join(loop.uncommitted) if loop.uncommitted else ""
        # The checks before review write no entry to the ledger, so their reason is here or nowhere.
        refused = "\n\n" + loop.refused if loop.refused != "" else ""
        ruling = wait(
            "The review loop used all of its rounds. Rule on each open finding: fix it now, or park it with the cost if it is wrong." + open_text(loop.ledger) + refused + uncommitted + draft_note + wontfix_text(loop.ledger, "\n\nThe fix lane declared these findings wontfix:\n"),
            name = "adjudicate",
        )

        # The ruling can take days. The settle agent is a dispatch like the others, so the pull request is read again first, with the head that the loop judged last.
        # A run that got no candidate has no gate: its head is the head of the sweep.
        if stopped_before(item, "before-settle", loop.head, guard):
            return item_value(item, loop.head, False, "stopped", loop.host_losses)

        settle = agent(
            name = "settle",
            prompt = "prompts/settle.md",
            model = _model(round_settings, "settle"),
            runner = _runner(round_settings, "settle"),
            fallback = _fallback(round_settings, "settle"),
            outputs = ["parked"] + (DRAFT_OUTPUTS if words != None else []),
            output_check = lambda result: _parked_problem(result.parked, "parked of the settle step of item " + item.id, round_settings["issue_headings"]),
            output_tries = 2,
            # The settle step edits the item worktree and calls no host: the engine pushes its head.
            idle_timeout = _idle(round_settings),
            sandbox = sandbox(),
            inputs = {"ruling": ruling.answer, "facts": project, "draft": words["said"] if words != None else {}},
            **scope
        )

        capped(settle, "settle", item)
        public_messages(project, item, "settle", settle.head_sha, [loop.head, "origin/" + base])

        # The settle agent commits the changes of the ruling and has no credential, so the engine pushes its head. The lease is the head that the loop pushed last.
        push(name = "push-settle", branch = item.id, head = settle.head_sha, expect = loop.head)
        sweep_lane_runs(project, item, "ci-sweep-settle")

        # The commits of the ruling can make the words of the draft false. No lane follows, so words that the draft may not hold are printed and the draft keeps the last ones.
        if words != None:
            words["said"] = draft_said(settle, words["said"])
            problem = write_words(project, base, words)
            if problem != "":
                print("the text of the draft was not changed: " + problem)

        # Each finding that the owner parked stays open after the last round: it gets its own issue, so it is not lost with the pull request.
        file_parked(project, settle.parked, "parked of the settle step of item " + item.id, withhold("settled"), round_settings["issue_headings"])

        return item_value(item, settle.head_sha, False, "settled", loop.host_losses)

    # The child never merges. It returns the head that the gate ran on and the verdict of the review, and the round lands every approved head of a pass in one batch (land).
    # `approved` is the verdict of the review. It gates the entry for the round and never approves the merge: our own pull request lands on the answer of a person or a trusted review in the forge.
    missing = changelog_missing(project.vars.get("changelog", ""), base, loop.gate.head, item.id)
    if missing != "":
        sweep(project)
        fail(missing)

    closes = work.closes
    part = False
    if work.review_line:
        part = loop.verdict == "approve" and not full
        closes = [issue_number(item.id)] if full and issue_number(item.id) != 0 else []

    # The approval is on the pull request, with the plan that the review judged the change against. The key makes a replay after a crash post it once.
    if loop.verdict == "approve":
        pr_comment(
            name = "approved",
            key = "approved",
            text = for_owner(
                foreign,
                "The review approved the head %s.%s%s\n\n%s%s" % (loop.gate.head, "\n\nThe review says that this change fixes a part of the item, so the item stays open." if part else "", "\n\n" + draft_failed_text(loop.review, public_rules(project, base)) if words != None and words["failed"] else "", work.basis, wontfix_text(loop.ledger, "\n\nThe review accepted these findings as wontfix:\n", forbid_text = public_rules(project, base))),
                foreign_notes(item, project, draft.number, head = loop.gate.head, count = wontfix_count(loop.ledger)).approved,
            ),
            forbid_text = public_rules(project, base),
        )

        # A foreign pull request also gets a review at the head that the gate ran on, with the fixed sentence and no agent text. The review is a comment: no approval is posted until the reviewer credential exists.
        # The step posts nothing, and its failure is returned, when the head of the pull request is no longer the gated head.
        if foreign:
            pr_review(
                name = "approved-review",
                key = "approved-review",
                pr = draft.number,
                head = loop.gate.head,
                event = "comment",
                text = foreign_notes(item, project, draft.number, head = loop.gate.head, count = wontfix_count(loop.ledger)).approved,
                forbid_text = public_rules(project, base),
                failure = "return",
            )

        # The threads that the approved head answers are resolved before the child returns, so the merge guard finds none of them open. An open run that passed this point replays without the question.
        if patched("answer-threads"):
            answer_threads(draft.number)

    value = item_value(item, loop.gate.head, loop.verdict == "approve", "" if loop.verdict == "approve" else loop.verdict, loop.host_losses, pr = draft.number, closes = closes)
    if part:
        value["part"] = True

    return value
