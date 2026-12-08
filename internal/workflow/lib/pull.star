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
