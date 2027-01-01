# Forge abilities

A forge is the service that holds the repository and its pull requests. Each backend is a child package of `internal/forge`. The core names no backend.

## Required and optional

The `Forge` interface holds the calls that every backend must make. A backend adds an optional ability by implementing one more interface. The engine finds an ability by type assertion on the forge. There is no registry to keep in step.

`forge.Has` tells whether a forge holds one ability. `forge.Need` checks a list of abilities and returns one error that names each missing ability. The error matches `forge.ErrNoCapability`. A backend can also implement `forge.Prober`, which makes a call to confirm that an ability works for the repository, for example when the host has switched code scanning off.

## Abilities

| Ability | Interface | If the forge lacks it |
|---|---|---|
| commit statuses | `Statuses` | The start refuses a project with a writer. The review verdict and the protection read need statuses. |
| opening pull requests | `Opener` | The step `pr_open` refuses with `ErrNoCapability`. |
| native stacks | `Stacker` | `pr_open` opens the pull request on the branch of its parent and makes no stack. |
| syncing a branch | `Syncer` | The round steps `round_sync` and the land step refuse. |
| issue assignees | `AssigneeReads` | The assignee watch of the preflight refuses. |
| the association of an author | `AssociationReads` | The engine cannot tell an item of the owner from a foreign one, and refuses. |
| ready marks | `ReadyReads` | The review poll refuses. |
| queued merges | `Queuer` | A pull request in a stack keeps the old refusal. |
| commit ancestry | `Ancestry` | The proofs of a merge that need it are not run. |
| commit trees | `Trees` | The tree proofs of a merge are not run. |
| check logs | `Logs` | A failed check shows no log. |
| security alerts | `AlertReads` | The start refuses a project with `security_alerts = True`. |
| posting reviews | `Reviewer` | The step `pr_review` refuses with `ErrNoCapability`. |
| resolving review threads | `ThreadResolver` | The step `pr_thread_resolve` refuses with `ErrNoCapability`. `pr_feedback` still reads the threads. |
| workflow runs | `Runs` | The start refuses a project with `vars.ci_once` true. The step `ci_sweep` refuses with `ErrNoCapability`. |
| setting the reviews of strangers aside | `HolderReads` | The start refuses a project with `merge_holders = "related"`. |
| labels and milestones | `Tagger` | The step `issue_edit` refuses with `ErrNoCapability` before any read. |
| merged pull requests | `MergedPullsRead` | The step `pr_merged` gives an empty list, so no row of the queue is delivered. A forge that has the ability and fails the read fails the step. |

`pr_edit` adds no ability. Every forge has `SetBody` and `SetTitle`, and each refuses a pull request that the token account did not write. No forge has a write that tests the old text, so `pr_edit` reads the text first and the race between the read and the write stays open.

`issue_edit` uses the ability `labels and milestones`. `Tags` reads the labels and the milestone of an issue or a pull request by its number, and `Require` refuses a label or a milestone title that the repository lacks. `AddLabels`, `RemoveLabels` and `SetMilestone` write one part each. A label name is compared without case, and a milestone title is compared as it is, in any state of the milestone. No method makes a label or a milestone: the route of GitHub that adds labels makes an unknown label, so the adapter lists the labels first, past the first page, and refuses an unknown name before the post. A label name with a slash is one path segment of the route and is escaped.

`pr_checks` adds no ability and no forge method. It reads the poster of each engine name through `ReadStatuses`, which gives the creator of each status. Every forge has `PRChecks`, which reads the check runs and the commit statuses of the head of a pull request. Each check carries its bucket and the raw state text of the forge. The GitHub adapter reads the bucket and the state from `gh pr checks --json`, which exits 0 on a pending check, and the Forgejo adapter reads the combined status of the head commit.

`ReviewThreads` reads the review threads of a pull request with every comment. `UnresolvedThreads` is the open part of that read, without the threads that `merge_holders` sets aside, so the merge check and `pr_feedback` count the same threads. Each backend reads at most 100 threads. A pull request with more than 100 threads is refused, never cut: the read fails, and so does `pr_thread_resolve` on that pull request, because it checks the id against the same read. A thread of more than 100 comments holds the first 100 and has `More` true. The read is not refused for it. A thread that the forge gives no path has an empty path. A thread that the forge gives no line, such as an outdated thread, has line 0.

An optional step refuses when it is used. The start checks only the abilities that a project needs: statuses for a project with a writer, security alerts for a project with `security_alerts`, and setting the reviews of strangers aside for a project with `merge_holders = "related"`.

## Project boards

No engine step writes a project board. The forge moves the cards with its own automations. On GitHub, turn on the built-in workflows of the project in the web page of the project, under Workflows: "Item added to project" sets the first column, "Item closed" and "Pull request merged" set Done, and an auto-add workflow adds the pull requests of the repository. The built-ins set no "In Progress" column when a draft opens, and an issue stays open until its pull request reaches the default branch. The old engine step that wrote a card is gone. A workflow file that calls it is refused as undefined, and a run that recorded it is refused on resume (module forge, version 18).

## Security alerts

A project with `security_alerts = True` makes each merge read the open alerts of the pull request at the gated head. One open alert refuses the merge before any write. A failed read also refuses the merge. The refusal text names each alert.

On GitHub the read is code scanning: `GET repos/{repo}/code-scanning/alerts?state=open&pr={n}`, filtered to the alerts of the gated head. A 403 or 404 means code scanning is off or the token lacks the scope, and the start refuses the project.

An empty alert list does not tell a clean scan from a head that has no scan yet. So the read first lists `GET repos/{repo}/code-scanning/analyses?sha={sha}`. A head with no analysis refuses the merge, and the error names `security_alerts`. A head with an analysis and no alert lets the merge go on. The merge retries a refusal later, so a scan that is still running does not block the pull request for good.

## Mapping

| Ability | GitHub | GitLab | Forgejo and Gitea |
|---|---|---|---|
| commit statuses | statuses API | external status checks | statuses API |
| native stacks | `gh stack` | not available | not available |
| security alerts | code scanning | vulnerability findings of the merge request | not available. `security_alerts` refuses the start. |
| draft pull request | draft flag | draft state | title prefix `WIP: ` |
| ready mark | ready event | draft state change | change of the title that takes the prefix off |
| author association | `authorAssociation`, also of each review | not read | derived: owner, organization member, collaborator, none. `Reviews` fills it for each approving review. |
| head in another repository | `isCrossRepository` | not read | the `repo_id` of the head and of the base differ |
| login and number of an author | `login` and `databaseId`, or `id` in REST | not read | `login` and `id`. An imported row gives none. |
| queued merge | merge queue | merge train | not available |
| posting reviews | pull request reviews API with `commit_id` | not built | pull request reviews API with `commit_id` |
| resolving review threads | `resolveReviewThread` mutation | not built | `POST pulls/comments/{id}/resolve` |
| labels and milestones | issues API: `POST` and `DELETE` of `labels`, `PATCH` of `milestone` | not built | issues API: `POST` of label ids, `DELETE` of one label id, `PATCH` of `milestone` |
| merged pull requests | GraphQL list of the merged pull requests of a base | not built | not built |

The GitHub and the Forgejo backends exist. The GitLab column records the intended mapping.

## Forgejo and Gitea

One backend, `internal/forge/forgejo`, serves both. The names `forgejo` and `gitea` in `forge = "..."` select it. Gitea has the same REST paths for every call that the backend makes. The tested instance is Forgejo 17.0.2. A Gitea instance is not tested yet.

The project names the instance in a block:

```
forgejo(url = "https://git.example")
```

The address is an `https` address with no path. The token is the `writer` credential of the project. The backend follows a redirect only to `https` on the same host and port, so the token never goes to another address. A redirect to another address is an error. A project with this forge and no `writer` refuses at the start, because every call of the backend carries that token. The backend sends it as `Authorization: token <t>`. The backend makes its own HTTP calls, so the depguard rule `no-http-client` excepts `internal/forge/forgejo/**`.

The backend holds the abilities statuses, opening pull requests, assignees, association, ready marks, ancestry, trees, posting reviews, resolving review threads, and labels and milestones. It lacks security alerts, native stacks, syncing a branch, queued merges, check logs and merged pull requests. A project that needs a missing ability refuses at the start with `ErrNoCapability`.

How the backend fills the gaps of the instance:

- The view of a pull request gives the changed files and the commits, with a call each. A commit has the address of its author and the login of the account with that address. An address with no account has an empty login, and the guard on linked accounts refuses it. The instance lists one author for each commit, so a co-author is only in the text of the message.
- A field of the view that the backend cannot give is `ErrNoCapability`, and the refusal names the field.
- A review thread is a conversation of the instance: the code comments with one review, one path, one side and one line. The side and the line come from `position` (new side) or from `original_position` (old side), because the instance prints one of them. The first comment by time and then by id is the root. The id of the thread is the id of the root. A conversation is resolved when its root has a resolver. A reply never has one. A comment with no resolver field is a refusal, because the instance then does not say which comments are resolved.
- `pr_thread_resolve` posts to `pulls/comments/{id}/resolve` with the id of the root. The instance answers 200 with the root comment. The backend accepts only an answer whose comment id is the id of the thread and whose resolver is set. Any other answer is a refusal that names the answer.
- A 403 is a refusal: the account has no permission to resolve the conversation. A 422 is a refusal: the comment is no code comment. Neither is `ErrNoCapability`. A 404 or a 405 is `ErrNoCapability` when the thread still exists, because then the instance lacks the route.
- A draft is a title that starts with `WIP:` or `[WIP]`, in any letter case. `SetDraft` adds or takes off the prefix `WIP: `.
- A ready mark is a change of the title that takes the prefix off. The account that changed the title is the poster.
- The association of an author is derived with up to two reads: a member of the organization of the owner, or a collaborator. The owner of the repository needs no read. A failed read is an error, never none. The same read gives the login and the number of the author, which `trusted_authors` compares. With that key, a list of pull requests, the reviews and the code comments cost one more read, which says whether the repository was imported.
- The instance gives the id of a commit where the tree id of the commit belongs. The tree id of a commit is the id that `git mktree --missing` gives the top entries of the commit, in a new bare repository that the backend removes after, so it equals the tree id that a gate computes with git. The host needs `git`.
- A status of a check that is `warning`, `failure`, `error` or unknown fails closed.
- Forgejo 15 and older, and Gitea, send the state `success` for a skipped job, with the description `Has been skipped`. The backend reads that status as skipped. Forgejo 17.0.2 sends the state `skipped`.
- Forgejo and Gitea do not start a workflow for the type `ready_for_review`.
- The instance lists a request for a review beside the reviews. The backend drops it, and it drops the request of an account that has a review.
- The instance names the rule of a protected branch only to an admin of the repository. A read with another token is an error, not a guess.
- The search takes a date as a time in UTC, because the instance refuses a date alone.
- A list that reaches 100 pages is an error. The backend never cuts a list.
- A merge at a given head sends `head_commit_id`. The instance refuses a moved head and merges nothing.
- A queued merge (`merge_when_checks_succeed`) does not check the pin when it arms the merge. So the backend does not claim queued merges. The live test `TestLive_QueuedMergeIgnoresThePin` is the evidence, and it fails the day the instance checks the pin.
- A Forgejo token has no permission for the files of CI: a token that can push can change a workflow file. So `CanWriteCI` answers from the `has_actions` field of the repository. Actions on is `yes`, and the start refuses whatever `ci_locked` says. Actions off is `no`, and the engine starts. An answer with no `has_actions` field is an error, and the start refuses.
- A pull request that the instance prints with no draft flag, no label list or no assignee list is an `IncompletePull`, as on GitHub.

The CI files are the folders `.forgejo/workflows/`, `.gitea/workflows/` and `.github/workflows/`. The backend has no command that gives a token the scope to change them.

The live tests run against a real instance. They have the build tag `forgejolive` and the gate does not compile them. The script `acceptance/1061.sh` of the round starts the instance and runs them. The Actions of that instance are off, so `CanWriteCI` answers `no` there and the live suite cannot seed a run. The live suite answers the read of the start of a check itself, and the unit layer covers that read.

## CI policy of a forge

The text of a merge names no forge. The backend registers the paths of its CI files and the command that gives a token the scope to change them. The merge request carries both values, so the refusal for a token that cannot change CI names the right file and the right fix for the forge of the project. A backend can register paths and no command. Then the refusal names the files and gives no fix.
