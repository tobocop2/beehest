# The reads of a gate result. A gate with no failed step and an unknown step gave no verdict about the code: it is void, not red.

def is_void(check):
    return not check.passed and not [s for s in check.steps if s["status"] == "fail"] and [s for s in check.steps if s["status"] == "unknown"] != []

def void_names(check):
    names = [s["name"] for s in check.steps if s["status"] == "unknown"]
    return ", ".join(names) if names else "unknown"

def is_host_void(check):
    return is_void(check) and len(check.host_loss) > 0
