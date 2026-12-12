# Release tag

A workflow that tags the commit that the gate passed.

## How it runs

- **The gate.** The gate runs in the lane of the item. A red gate ends the run with no tag.
- **The tag.** `push_tag` pushes the tag `release-<item id>` at the head that the gate saw. The engine process pushes, so no step needs a credential.
- **A replay.** A tag that is at the head already is no error, so a resume after a crash between the push and the record passes.
- **A tag never moves.** A tag at another commit stops the step, and the tag on the remote stays. Push another tag.

## Files

- `workflow.star`: the workflow (`main`).
- `project.star`: the project file to copy to `projects/<name>.star`.
