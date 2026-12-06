# The review threads of a pull request: read the unresolved threads of chosen reviewers, and resolve the ones that a fix answered.

def resolve_answered(name, answered, authors = [], pr = 0):
    """Resolves each thread of the pull request whose id is in answered, and returns the ids of the threads that this call resolved.

    The call reads the unresolved threads of the logins in authors (all logins when authors is empty, bots included), and resolves only a thread that it read, so an id that is
    no unresolved thread of the pull request is skipped and writes nothing. pr is the pull request, or 0 for the pull request of the item.
    A thread that a reviewer resolved in the meantime gives changed false and is not in the answer. A resolve that a forge refuses is returned as the field error, and the call goes on.
    name makes the step names of the call unique.
    """
    read = pr_feedback(name = name + "-read", pr = pr, authors = authors, bots = True, state = "unresolved")
    done = []
    for thread in read.threads:
        id = thread["id"]
        if id not in answered:
            continue
        result = pr_thread_resolve(name = name + "-" + id, thread = id, pr = read.number, failure = "return")
        if result.resolved and result.changed:
            done.append(id)
    return done
