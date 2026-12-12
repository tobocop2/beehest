# The text of the open pull request of the item: replace the title, the body or both, and refuse the write when the text moved since the workflow read it.

def edit_pull(name, title = "", body = "", expect_title = "", expect_body = "", forbid_text = []):
    """Replaces the title or the body of the open pull request of the item, and returns the result of pr_edit.

    An empty title or body leaves that part as it is. expect_title and expect_body are the text that the workflow read: the call refuses to write a part whose text on the forge is another text.
    An edit that a forge refuses is returned as the field error, and the call goes on. name makes the step name of the call unique.
    """
    return pr_edit(
        name = name,
        title = title,
        body = body,
        expect_title = expect_title,
        expect_body = expect_body,
        forbid_text = forbid_text,
        failure = "return",
    )

def tag_pull(name, number = 0, add = [], remove = [], milestone = "", copy_from = 0, forbid_text = []):
    """Adds and removes labels and sets the milestone of an issue or a pull request, and returns the result of issue_edit.

    A number of 0 is the open pull request of the item. A label that is on the target already, and a milestone that is set already, write nothing. copy_from adds the labels of another issue and sets its milestone, and removes nothing.
    A label or a milestone that the repository lacks is returned as the field error, and the call goes on. name makes the step name of the call unique.
    """
    return issue_edit(
        name = name,
        number = number,
        add = add,
        remove = remove,
        milestone = milestone,
        copy_from = copy_from,
        forbid_text = forbid_text,
        failure = "return",
    )

def pull_checks(name, pr = 0, require = []):
    """Reads the CI result of the pull request of the item, or of pull request pr, once, and returns the result of pr_checks.

    The call never waits. A workflow that waits loops over pull_checks and sleep. name makes the step name of the call unique.
    """
    return pr_checks(name = name, pr = pr, require = require)
