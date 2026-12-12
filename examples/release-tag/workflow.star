# A workflow that tags the commit that the gate passed. Add an item with `beehest item add`, then run it with `beehest run <item> --workflow workflow.star`.
# The engine pushes a lightweight tag and never moves one: a second run at the same commit passes, and a run at another commit stops at the tag.

# The tag of an item is this text followed by the id of the item.
TAG_PREFIX = "release-"

def main(item):
    check = gate(name = "check")  # The gate command is the one in the project file.

    if check.passed:
        push_tag(name = "tag", tag = TAG_PREFIX + item.id, head = check.head)
