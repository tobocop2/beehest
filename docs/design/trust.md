# The trust boundary

Part of the [beehest architecture](../architecture.md).

The rule for every decision here: a rule that the forge or the operating system can enforce is not a rule of beehest. beehest asks the forge adapter for a capability and verifies what the forge enforces. beehest holds no credential where an agent can reach it. If a forge lacks a capability, the engine refuses with a clear error. It never falls back to custom code.

## Status

This page is the design. The pages [Sandbox](sandbox.md) and [Merge](merge.md) describe the code as it is today.

Built: the `credentials` key with the `writer` role, the `file` and `command` loaders, the empty `GH_CONFIG_DIR` and `GH_PROMPT_DISABLED=1` of each `gh` call, the credential helper of each git call to the remote, the redactor prefixes and the start probe. The `git` calls that reach a remote (clone, fetch, ls-remote and push) run as the `writer` of a project that has `credentials`. A project with `credentials` starts only when its `source` is empty or an `https://` address, because the token serves https only. The credential helper of a git call answers for the https protocol and the host of the address of that call, and gives nothing for any other host. The client commands that reach the remote (`cancel`, `resume`, `answer` and `send`) refuse a git call to the remote of a project with `credentials`, because they do not load the token. A project with no `credentials` key keeps the login of the owner, and its git calls to the remote read no git config at all. The system and global config files are off, and no `GIT_*` variable of the process reaches the call. A `core.sshCommand`, a `url.insteadOf`, a `core.hooksPath` or a `credential.helper` in those files does not run and does not redirect a clone, a fetch or a push, whenever an agent wrote it. The call keeps the network names `GIT_SSL_CAINFO`, `SSL_CERT_FILE`, the proxy variables and `PATH`. For an https remote, the engine reads the token with `gh auth token --hostname <host>` when it starts, before any agent step. The token goes to git through the helper that answers only for the https protocol and that host. The client commands read the token when they start. The `gh` config is data and runs no program for that command. If the owner has no `gh` login for the host, the engine refuses the call and the error names the host and says `gh auth login`. For a host that is not GitHub, declare `credentials`. The engine holds a token that it read and does not hold a failed read, so the next call after `gh auth login` reads the token again and needs no restart. An ssh remote reads no git config either, and the call keeps `SSH_AUTH_SOCK` and `HOME` for the SSH agent and `~/.ssh`. An `ssh` setting in `~/.ssh/config`, such as `ProxyCommand`, is not a git setting. This rule does not cover it, and a process of the same user can write that file when the sandbox is off. The push repository of a project is a bare repository in the state folder. Before each call that reaches the remote from it, the engine checks its config against the allow list of the clones and refuses the call when it holds another key, so a `core.sshCommand` there does not run. The helper of the owner needs the variables of the engine process, and the call keeps `PATH`, `HOME`, `TMPDIR`, `XDG_CONFIG_HOME`, `GH_TOKEN`, `GITHUB_TOKEN` and `GH_CONFIG_DIR`. An ssh remote needs no git config: `ssh` reads `~/.ssh`, and the call keeps `SSH_AUTH_SOCK` for the SSH agent. An `ssh` setting in `~/.ssh/config` is not a git setting, and this rule does not cover it. The engine commits in an item worktree are unsigned. The engine's own git calls start with no global config, so the `commit.gpgsign`, `gpg.program` and `user.signingkey` of the owner do not apply. A signing program named in a config that an agent can write is the same hole as a `core.fsmonitor` command. If a project requires signed commits on its branches, the engine commits fail that rule. The start probe checks the environment of an agent step and a command step. A command step that does not set `sandbox` still runs as the owner.

Also built: the engine `push` step, the base program of the local gate (see [gate.md](gate.md)), and the environment of an agent step in the section "An agent step holds no forge credential": no `SSH_AUTH_SOCK`, and for a sandboxed shell a new empty `HOME`, `GIT_CONFIG_GLOBAL=/dev/null` and the git identity of the engine. The agent steps of the `local`, `queue` and `remediation` examples list no network host: the engine pushes, opens the pull request and, for the sync resolve and the take-over review, fetches what the agent reads before it starts. The owner command `beehest gate --own-program` posts the `beehest/gate` status of its head: `success` for a pass and `failure` for a red gate.

The engine `push` step of a project with a `source` and no forge pushes to that `source`. With no `credentials`, git runs that push under the login of the owner; with a writer credential, it runs as the writer. The branch is the one that the workflow names, and an empty `expect` pushes with no lease, so git takes only a new branch or a fast forward. The `push_tag` step takes the same path with the same credential and the same allow list. It pushes a lightweight tag with no force and no lease, so git refuses to move a tag. The writer credential needs the right to create tags, and a tag rule of the forge refuses the push.

This list is not complete. Not built yet: the `Login` forge method, the `reviewer` role and the `login` field of `credential`, the `As(role)` forge calls, the status posts of a `gate` step of a workflow (only the batch `merge`, the sync landing `round_land` and the owner command post a status; see [merge.md](merge.md#commit-statuses)), and the network lists of the `swarm` example, whose agent steps still push and open pull requests themselves. The ledger lift is also design only. The sandbox is on by default, as the section below says. Of the claim lease, the push with a lease on an expected head, the merge pinned to the head and `claim_stop` are built; the fence head in `round_items`, and an empty `expect` that refuses a branch that exists, are not. The ruleset in this page is not posted.

## The threat model

There are three trust levels. Each decision below names the level that it protects against.

| Level | Who | Holds | May do |
|---|---|---|---|
| Owner | The owner and the engine process that the owner starts | The `writer` credential (by default a token of the owner's own account), the optional `reviewer` credential, the `gh` login of the owner, the SSH agent | Everything. The engine reads each credential once at start and holds it in memory only. |
| Agent | Every agent step, ours or a model's | A worktree, a network allow-list, the model token of its CLI | Edit files and commit in its worktree. Nothing on the forge. |
| Outside | Issue text, a foreign pull request, the code of its head | Nothing | Reach an agent prompt as data, and a sandboxed review step on a host with no credential. |

The boundary between Owner and Agent is the operating-system sandbox, and the absence of any forge credential in the reach of the agent. The boundary on the forge is the ruleset. No identity that an agent can reach can push to `integration/**` or merge. No merge happens without the required statuses at the head.

An agent step that runs without the sandbox runs as the user id of the owner. It can read any file and the login keychain of that user. No scrub of the environment changes that. So an unsandboxed agent step is never a trust boundary, and no part of this design relies on one.

## Identities

beehest needs no second account. The engine holds one credential, `writer`, and uses it for every push, status, comment and merge.

| Mode | Credentials | What the forge requires |
|---|---|---|
| Default | `writer` only: a fine-grained token of the owner's own account | `beehest/review` and `beehest/gate` at the head. A pull request into `main` also needs its CI run to pass. A pull request into an integration branch has no Actions check. No approval. |
| Optional | `writer` and `reviewer`: one bot account | The same, plus one native approval from a non-author. |

In the default mode the independent review verdict is the commit status `beehest/review`. The engine posts it at the reviewed head. The owner is the author of the pull request, so the owner cannot approve it. The owner posts `beehest/review` by hand when needed.

In the optional mode the engine also submits a native approval as the `reviewer` bot. The bot is a collaborator with write access, because only an approval from write access counts. Only the engine holds its token.

No mode needs a GitHub App. An App token source for the `reviewer` role can come later as an option in the GitHub adapter. It is not the default.

### Credential config

The project file gets one key:

```
project(
    ...,
    credentials = {
        "writer": credential(command = ["security", "find-generic-password", "-s", "beehest-writer", "-w"], ci_locked = True),
        "reviewer": credential(file = "~/.config/beehest/credentials/reviewer.token", login = "<bot login>"),  # optional
    },
)
```

- `credential(file?, command?, login?, ci_locked?)` takes exactly one of `file` and `command`. There is no `env` source: the start block of the environment of the engine stays readable by `ps eww` and `/proc/<pid>/environ` (see "Platform gaps"), even after the engine removes the variable.
- `file`: a path inside `~/.config/beehest/credentials/`, mode 0600, in a folder of mode 0700. The loader refuses any other mode and path.
- `command`: an argument list, run once at start with no shell. Its trimmed output is the token. Examples: the macOS keychain, the Linux Secret Service, `gh auth token`. The token of a `gh` login usually has the `workflow` scope, and the start check refuses such a token (see "The CI lock").
- `ci_locked`: optional, `True` or `False`, default `False`. The owner states that the token has no Workflows permission. Set it for a fine-grained token, whose permissions the engine cannot read.
- `login`: optional. The engine reads the login of the token at start with the forge method `Login` and refuses when it differs.
- A workflow that pushes, posts or merges needs `writer`. Without it, `beehest check workflow` refuses.
- `tracker`: the API token of a Jira account, for a project with `tracker = "jira"`. The engine reads it at start, probes it like the `writer` token, and sends it only to the `site` of the `jira` block. A `tracker` credential takes no `ci_locked`, because it changes no CI file. A project that declares only `tracker` has no writer, so no source rule applies.

The recommended `writer` token on GitHub is a fine-grained token of the owner's account. It covers the project repository only. It has Contents, Pull requests, Issues and Commit statuses at read and write, Metadata at read, and no Workflows permission.

### The engine proves that agents cannot read the credentials

1. Every source is read in the engine process. No agent spec, workflow input, step output, event, error text or record holds a token.
2. A `file` source must lie under `~/.config/beehest`, which is on the sandbox credential list.
3. A `command` source keeps the token in the keychain or keyring. Both are on the credential list.
4. The engine builds the environment of a probe agent step. It refuses to start when that environment holds a token value or any of `GH_TOKEN`, `GITHUB_TOKEN`, `GH_ENTERPRISE_TOKEN`, `GITHUB_ENTERPRISE_TOKEN`, `GITLAB_TOKEN`, `CI_JOB_TOKEN` or `SSH_AUTH_SOCK`.
5. A project with the sandbox on refuses an unsandboxed agent step.
6. The redactor knows the prefixes `ghp_`, `gho_`, `ghs_`, `github_pat_` and `glpat-`.

### An agent step holds no forge credential

1. The tokens live in the forge adapter. No agent spec has a field for one. Each forge call runs as one role, with that token and an empty `GH_CONFIG_DIR` and `GH_PROMPT_DISABLED=1`. A call with no credential for its role fails closed. No step uses the `gh` login of the owner.
2. The environment allow-list of an agent drops `SSH_AUTH_SOCK`.
3. The CLI process of an agent step keeps the `HOME` of the owner, so that its login works. The shell of a sandboxed step gets a `HOME` that is a new, empty folder of that step, in a temporary folder that the engine makes for the step and removes when the step ends. The shell of a sandboxed step also gets `GIT_CONFIG_GLOBAL=/dev/null` and `GIT_CONFIG_NOSYSTEM=1`. It sets `GIT_AUTHOR_*` and `GIT_COMMITTER_*` to the git identity of the engine for the work folder, so its commits carry that identity. No agent code sets `GH_CONFIG_DIR`: an agent step holds no forge credential in its environment, and the sandbox denies the `gh` config of the owner.
4. The sandbox denies `~/` and the credential list. No network list names `github.com`, so `git push` over HTTPS has no host.
5. The engine pushes, not the agent. A `push` step runs with `--force-with-lease=refs/heads/<branch>:<expect>`. It is a recorded step, so a replay does not push again. The prompts contain no push line. A `push_tag` step pushes a tag the same way, with no force and no lease.
6. A `command` step gets no forge token. A workflow cannot ask for one. It gets the same environment as an agent step, so it has no `SSH_AUTH_SOCK`.

### Command steps

A `command` step runs code that an agent wrote (`make`, tests, the gate program), and it runs as the user id of the owner. So an unsandboxed `command` step is not a trust boundary. It can read the `gh` config, the keychain, any file by its absolute path and the environment of the other processes of the owner, beehest included. A new empty `HOME` does not close that: a keychain login and an absolute path stay open, and an empty home breaks `go`, the git identity and `bd`.

Two rules close it.

- A forge write is not a `command` step. The round writes (`pr_take`, `round_sync`, `round_land`, `integration_pull`, `round_cut`) are engine builtins that run as `writer`, and so is `pr_review`, which posts a review on a foreign pull request at the head that the workflow read. The round writes [serve rounds](workflow-api.md#the-functions-that-serve-rounds) and can change in any release. It posts no approval until the `reviewer` credential exists. The engine step `pr_fetch` also runs in the engine process: it fetches the head of a pull request from `refs/pull` with the hooks off and leaves the item folder as it is, so the fetch never runs the program of that pull request and no `command` step touches the remote. A take refuses a pull request that another open run of the engine already holds by a take. The `remedy` step that stays (`report`) and `beehest check gate-list` only read.
- A `command` step that runs agent-written code sets `sandbox = sandbox()` (see [`sandbox` of `command`](workflow-files.md#sandbox)). It reuses the enforcer of the gate (`cmd/beehest/gatesandbox.go`), and its plan is the plan of the gate: the system folders, the work folder and the `sandbox_read` and `gate_allow_write` paths of the project. The Go folders come only from those two keys, and the home folder of the owner is never granted. A step that leaves `sandbox` out keeps today's behavior.

An unsandboxed `command` step that is left is a limit. Until the sandbox covers it, the ruleset stays unposted while such a step can run agent code.

### Limits

| Channel | Mechanism or limit |
|---|---|
| `SSH_AUTH_SOCK` variable | No allow-list (agent, `command`, usage reader) holds it, `env` refuses the name in a `command` or `write` call, and a sandboxed gate drops it. Keys that the agent holds are out of reach. A step keeps `HOME`, so `ssh` still finds a key file in `~/.ssh`. That is a limit for an unsandboxed step. A sandboxed step denies `~/.ssh`. |
| The agent socket, a file | A sandboxed step: the engine adds the path of its own `SSH_AUTH_SOCK` to the deny list of the plan, with the target when the socket is a link, and `~/.ssh` is denied. Whether the deny of a file also stops a connect to a Unix socket is not measured (`make smoke-sandbox` is owed). On Linux [the outer layer](sandbox.md#the-outer-layer-on-linux) of a Claude step also closes the sockets of the host, with the limits that it names: an agent socket outside `/run` and `/tmp` stays open for its first minute. An unsandboxed step can find the socket. This is a limit. The sandbox default closes it, because a project with the sandbox on refuses an unsandboxed step. |
| The gate step | A gate under the sandbox of the project gets the variables of a `command` step and those that `gate_env` names. `gate_env` cannot name a variable that [`project(...)`](configuration.md#project) refuses there, `CLAUDE_CODE_OAUTH_TOKEN`, `OPENCODE_PASSWORD` and `SSH_AUTH_SOCK` included, and the plan refuses a read or write path that holds the socket. A gate with no sandbox keeps the variable and runs as the owner. That is a limit. |
| The OpenCode launch | It has the same `HOME` as the Claude launch and the same allow-list, so it has the same channels. They are not measured. |
| The Go module download | Just before the CLI of a sandboxed step starts, the engine runs `go mod download all` on copies of the `go.mod`, `go.sum`, `go.work` and `go.work.sum` files that the agent can write. This adds network reach for the engine: it asks `proxy.golang.org` and `sum.golang.org` for the module paths and versions in those files. A module path names a host, and the proxy fetches a module it does not hold from that host. So an agent can send data that it chooses, in a module path, to a host that it chooses, through the proxy. The download runs in a fixed environment with an empty `HOME`, `GOENV=off`, no `direct` fallback and `GOTOOLCHAIN=local`. So it sends no token and no file of the owner, runs no git, and downloads no toolchain. The go command runs no code of a module at download (go.dev/blog/supply-chain). The go command runs in a folder of the engine, never in the worktree. The engine copies only regular files: a link in a module file path, or a `use` or local `replace` path outside the worktree, stops the download. Two more downloads, in their own copies, ask whether the build needs a `go.sum` line that the committed file lacks. They name the same modules and run in the same fixed environment. The engine writes the new `go.sum` lines back only when the build needs one, as a new file that replaces the old one. A tidy `go.sum` stays byte-identical. It makes that file with an exclusive create and no execute bit, so no write follows a link or reuses an entry that the agent planted, and an entry at its name stops the write-back. The step reads the cache of its own project and cannot write it. The network allow list of the step is unchanged. Private modules are not served. |
| The token file of the `file` source | An unsandboxed step can read it. This is a limit, closed the same way. The sandbox denies `~/.config/beehest`. |
| The git credential helper of the owner | An unsandboxed step reads `~/.gitconfig`. The engine sets `GIT_CONFIG_GLOBAL=/dev/null` for its own git calls in a clone or a worktree and for its forge calls of a project with credentials. The token of a call is readable by the same user while the call runs (`ps eww`). This is a limit. |
| The history of the work folder | The deny of `.env*` covers the files of the tree. A shell in a sandboxed step can read the content of any file in any commit of the work folder with `git show <rev>:<path>`, so it can read a `.env` file that a commit stored, removed or tracked. The engine cannot grant a part of an object store, and the object store holds every commit, pushed or not. This is a limit. Rotate the secret of a `.env` file that any commit stored, and keep a local `.env` file untracked. See [The history of the work folder](sandbox.md#the-history-of-the-work-folder). |
| The start check | It sees the environment that the engine builds. It cannot see files, so it checks the environment channel only. |

### The CI lock

The CI of a head runs with the workflow files of that head. A workflow that an agent wrote could ask for `statuses: write` and post `beehest/review` itself. Two rules stop that.

- The `writer` token has no Workflows permission. GitHub refuses a push that creates or updates a workflow file with such a token. The forge enforces this, not beehest.
- On Forgejo and Gitea, a token has no Workflows permission, so any token that can push can change a workflow file. There the lock is the Actions switch of the repository: with Actions off, the instance runs no workflow. Turn Actions off in the settings of the repository. `ci_locked` changes nothing there.
- `ci.yaml` has `permissions: contents: read`, so the code that `check` and `test` run cannot post a status.

A lane that must change a workflow file is held for the owner. The owner lands that change by hand. In a project with `credentials`, `merge` refuses a pull request that changes `.github/workflows/` with exit code 3 and reads nothing from the forge.

At start, for each project with a `writer`, the engine asks the forge adapter, as the writer, whether the token can change CI files. The check runs once for `run`, `serve` and the owner command, before any step. A read that fails refuses the start. A project with no forge has no one to ask, so its answer is `unknown`. The answers:

- `no`: the engine starts.
- `yes`: the engine refuses to start, whatever `ci_locked` says. On GitHub, a classic token whose scopes hold `workflow` gives `yes`. On Forgejo, a repository with Actions on gives `yes`.
- `unknown`: the engine starts only when the `writer` entry sets `ci_locked = True`. A fine-grained token on GitHub gives `unknown`, because the engine cannot read its permissions. `ci_locked` is the statement of the owner that the token has no Workflows permission.

On GitHub the answer is the `scopes` field of the active account on github.com in `gh auth status --active --hostname github.com --json hosts`. The engine reads the JSON only, never the text. Scopes that hold `workflow`, in any case, are `yes`, and scopes without it are `no`. GitHub shows scopes only for a classic or an OAuth token, so an account with no scopes is `unknown`. These answers are a read that failed: a failed exit, JSON that the engine cannot read, no active account on github.com, and a login that GitHub did not accept. A gh older than the `--json` flag of `auth status` fails the read. beehest needs gh 2.94.0 or newer.

On Forgejo and Gitea the answer is the `has_actions` field of the repository read, `GET /api/v1/repos/{owner}/{repo}`, as the writer. `true` is `yes` and `false` is `no`. An answer with no `has_actions` field is a read that failed. The engine reads the switch at each start. If the owner turns Actions on while the engine runs, the lock is off until the next start, which refuses.

## The forge enforces the merge

### The ruleset

The owner posts the ruleset in [`trust/integration-ruleset.json`](trust/integration-ruleset.json):

```
gh api -X POST repos/tobocop2/beehest/rulesets --input docs/design/trust/integration-ruleset.json
```

It protects `integration/**`. It requires a pull request, resolved review threads, and the statuses `beehest/review` and `beehest/gate`. GitHub CI runs on pull requests into `main` only, so the ruleset names no GitHub Actions check. It requires 0 approvals and has no bypass actor.

- `beehest/review` and `beehest/gate` name no source. A status that a user token posts has no App to name. GitHub shows the author of each status in the merge box. Without an App, the ruleset cannot restrict the source of these two statuses. The CI lock and the empty credential list of agents take its place.
- Who can post a status: users with push access, and an Actions token with `statuses: write`. Here that is the owner, the engine with the token of the owner, and an installed App with Commit statuses write (owner step 4). The CI lock rules out the Actions token.
- A status belongs to one commit. A new push makes a head with no `beehest/review`, so a stale verdict cannot pass.
- `required_approving_review_count` is 0 because the owner is the author and cannot approve.
- `bypass_actors` is empty, so the admin role of the owner does not bypass the ruleset. The owner can still edit it. No agent can.
- `strict_required_status_checks_policy` is false. `merge` merges members one after another into a moving base. A strict policy would make each later member out of date. The union gate of the batch holds the up-to-date property instead.

### The optional mode

With a `reviewer` credential, the owner posts [`trust/integration-ruleset.reviewer.json`](trust/integration-ruleset.reviewer.json). It sets one required approval and `require_last_push_approval`. The approval of the bot must come from write access. No document proves that the approval of a bot counts, so the owner checks it on a probe repository first (owner step O4).

### What each mode stops

| Threat | Default | Optional |
|---|---|---|
| An agent merges, approves, pushes to integration or posts a status | Stopped: the agent holds no credential | Stopped |
| The CI of a head posts `beehest/review` | Stopped by the CI lock | Stopped by the CI lock |
| A stale verdict on a new head | Stopped: statuses are per commit | Stopped: per commit, plus `require_last_push_approval` |
| An App that the owner installed with Commit statuses write posts `beehest/review` | Not stopped. Owner step 4 lists the installed Apps. | Not stopped for the status. Stopped for the approval. |
| The owner posts a status or merges by hand | Allowed: it is the authority of the owner | Allowed |
| A bug in the engine posts `success` for a red review | Not stopped: the engine is trusted code | Not stopped |
| A stolen `writer` token | The full power of that token on the repository | The same. The attacker still lacks the approval. |
| Telling the work of the engine from the work of the owner in the history of the forge | Not possible: both are the owner. The status description names the run and the gate key. | The reviewer bot is visible. |

### The merge checks no flag

The merge request carries no flag that says a head is approved. Own work merges only on a recorded event that the merge reads itself: the answer of a person to a wait with `to` and `via`, or an approving review of the exact head by the owner, a member or a collaborator, as the forge reports it for that review. The engine cannot approve its own work, because its own logins, its runners, the writer login, the author of the pull request and the authors and committers of its commits never count.

The review route reads the author association of the reviewer. A reviewer is trusted when the association is `OWNER`, `MEMBER` or `COLLABORATOR`. A read-only collaborator has the association `COLLABORATOR` and counts, because the forge reports no permission level with the review. The engine adds no permission read for this. Treat each owner, member and collaborator of the repository as trusted to approve.

The merge reads the login of the writer role to exclude it from the approvers. If the forge cannot tell the login, for example with a GitHub App token, the merge refuses work of the owner and merges other work as before. A sync landing that cannot read the writer login posts the gate status alone, looks for no approval, and goes on. Without the login, the landing cannot tell the writer from an approver. So it drops every approval. A review on the forge is dropped, and an answer to the wait `approve-sync-<pr>` is dropped too. The landing posts no `beehest/review` status. If the ruleset of the base requires `beehest/review`, the forge refuses that merge, although a person approved it. To fix this, give the forge a token whose login the forge reports.

The guard 0 of `merge` reads the own logins from the request, which the workflow writes, and the writer login from the forge. A workflow that leaves a login out of its own list does not lose the writer login. The forge refuses a merge without the required statuses at the head. The engine merges pinned with `--match-head-commit`. Before any write, `merge` reads the rules of the base and names what the base does not require (the protection guard in [merge.md](merge.md)). The base of a round is a value of the workflow, so the engine does not read it at the start of the run. The first `round_pass` of a round does: with a `writer` entry in `credentials`, it fails on a base that lacks a rule, and its message names the rule. With or without `credentials`, it also fails on a base that [accepts no merge commit](merge.md#a-base-that-accepts-no-merge-commit). The merge reads the base again before it writes.

### The forge capability methods

Each adapter maps these methods to its forge. A forge that cannot do one returns `forge.ErrNoCapability` with the reason, and the engine refuses. [forge.md](forge.md) lists every ability and what happens when a forge lacks it.

| Method | GitHub | GitLab | Forgejo |
|---|---|---|---|
| Call as a role | `GH_TOKEN` per call | `GITLAB_TOKEN` per call | token per call |
| Push at an expected head | `git push --force-with-lease` | the same | the same |
| Post a status | `POST repos/{repo}/statuses/{sha}` | external status check response | `POST repos/{repo}/statuses/{sha}` |
| Post a review | `POST pulls/{n}/reviews` with `commit_id` | approve at the head SHA | `POST pulls/{n}/reviews` with `commit_id` |
| Read the protection | rules for the branch | approval rules and status checks | branch protection |
| Login | `gh api user` | `GET /user` | `GET /user` |
| Can the `writer` change CI files | `yes` for a classic token with the `workflow` scope, `unknown` for a fine-grained token | `no` when the CI file lives in another project | `yes` when the Actions of the repository are on, `no` when they are off |
| Merge at a given head | `--match-head-commit` | merge with the head SHA | `POST pulls/{n}/merge` with `head_commit_id`. A moved head gives 409 and merges nothing. |
| Queued merge | merge queue | merge train | not available |

The default mode on GitLab needs external status checks, which is an Ultimate feature. On a lower tier the adapter reports the capability missing and the engine refuses. On Forgejo, branch protection takes a status context pattern and refuses a merge until it succeeds. The Forgejo backend is `internal/forge/forgejo`, and [forge.md](forge.md) describes it. A Forgejo queued merge (`merge_when_checks_succeed`) does not check the pin when it arms the merge, so the backend has no queued merge and a stack merge refuses. The `writer` token sends `Authorization: token <t>`, and the push uses the same credential helper as on GitHub.

## Merge queue

`tobocop2/beehest` is a public repository of a user account on the free plan. GitHub offers a merge queue for public repositories of an organization, or for private repositories on Enterprise Cloud. So this repository cannot use one.

`merge` is the landing path. It gates the union of the members once and merges each member pinned with `--match-head-commit`. Under the ruleset the forge also checks each member merge: the required statuses and the resolved threads. The refusal for an unresolved thread holds no comment text, because the land step writes the refusal under the credential of the owner and any account can comment on a pull request. The thread query asks the forge for the author and the link of the first comment only, and the refusal names each thread by line and link. Every other refusal of the merge follows the same rule: it holds no name of a check, no error text, no login, no path and no address that another account wrote. The text goes to the detail of the refusal, which reaches the run record and not the comment. Only the two required contexts of the ruleset keep their names.

A project of an organization can use a merge queue instead. That variant is not built. To get one, the owner moves the repository to an organization. That changes the URLs and the repository access of the token, so it is a decision of the owner.

## The sandbox is on by default

An unset `sandbox` in a project gives `on`, and `beehest check config` prints one note for each project with no key. `sandbox = "off"` stays, as an explicit choice of the owner for the whole project. `beehest run` prints one line that names it at the start of every run of such a project.

A step with `sandbox = None` in a project with the sandbox on is refused by `beehest check workflow` and does not start. A step that needs `docker` runs as a `command` step.

The engine also refuses such a step at the agent call, before it picks a login. The refusal fails the run, and `beehest resume` refuses it again. To go on, set `sandbox = "off"` in the project, run `beehest cancel <item>`, then run `beehest run <item>`. Every run stores its sandbox mode, on or off, when it starts. Only a run recorded before the mode was stored has none, and it runs with the mode off.

The step fails closed: no sandbox capability, Windows, a CLI below the minimum version or an unreadable version ends the step `not-started`. No adapter falls back to an unsandboxed run. The version call of a CLI that the enforcer confines (Gemini, OpenCode, and Claude when the step names an outer enforcer) runs under the enforcer of the step, with the write paths of the step reduced to the temporary folder and the run folder. Landlock, Seatbelt and bubblewrap close the network for the call. Bubblewrap, the outer enforcer of Claude, leaves the network open for the step, and closes it for the call with a new network space (`close_network` in the plan). The resume check of OpenCode (`opencode --version` and `opencode export`) runs under the enforcer of the step in the same way, with no network and no write path beyond its own run folder. The usage read of Claude runs under the outer layer on Linux with the login folder of the runner and its own temporary folder (`CLAUDE_CODE_TMPDIR`, made before the read and removed after it) as its only write paths, and keeps its network. On macOS it runs under Seatbelt with the same write paths, the proxy with two hosts as its only network, and the lookup of the Keychain service (`keychain` in the plan). On a system with no layer it does not start the CLI. A version call that the enforcer cannot start ends the step `not-started`.

A step with no sandbox has no command control. The engine reads no text of a shell command, so the sandbox is the only layer that confines the shell. A step on a runner with no sandbox (Codex) has the same limit.

A project with `sandbox = "off"` still gets the environment of an agent step described above. It still runs as the user id of the owner, so beehest treats such a project as trusted input only.

A foreign item refuses to start when the project has the sandbox off, when no cluster of its `build_host` is declared `host(..., credentials = "none")`, or when one such cluster fails its check. The check runs on every credential-free cluster. An item is foreign when another account wrote its issue or its pull request. Only the account that the forge reports as `OWNER` is the owner: a member or a collaborator of the repository is another account. An account that the project lists in `trusted_authors` counts as the owner here (see [the accounts that a project trusts](#the-accounts-that-a-project-trusts)). The engine reads who wrote the item at a recorded step named `origin`, before the claim. A refused item takes no claim and starts no agent. The engine checks again at each later `pr_read` and `preflight` of the item of the run, because a pull request can open after the start. A read names the item of the run when its `id` is left out, is the same text, or names the same item in the tracker. Only a `github` tracker keys two spellings as one item: there, in a run of `0412`, the id `412` names issue 412. The `local` and `beads` trackers key an item by its exact text, so `0412` and `412` are two items. Both calls refuse an `id` that is not an item id, such as `#412`, before they read. A read whose tracker cannot answer whether the `id` names the item of the run fails and ends the run. Each of these reads finds the pull request once and reads its author on that same pull request, so the check and the result never name two pull requests. A `pr_read` or a `preflight` of another item reads the pull request of that item and not its author, so it cannot fail on that read. A read that fails counts as foreign. When the tracker is `github`, the engine reads the author of the issue through the GitHub access of the tracker, also when the project has no `forge` key. A project with no `forge` key reads no pull request. When the tracker is not `github`, the engine asks the tracker who created the item: a card of the `trello` tracker and an issue of the `jira` tracker are foreign when another account created them, and the `local` and `beads` trackers write only owner items. A tracker that cannot name an author is an error, and an error counts as foreign. An item of a round has no tracker issue and no author.

A run that holds a foreign item builds only on a cluster declared `credentials = "none"`. The step `origin` records the first such cluster of the project, and a later `pr_read` or `preflight` that finds a foreign pull request records it too. From then on, a `gate`, a `command` and a `host_up` that name no cluster use that cluster. A `command` or a program `gate` with no `host` runs there as a host job, never on this machine, so such a call that sets `stdin`, `env`, `sandbox` or `max_new_processes` is refused with a text that names the cluster. A `host_up` that names a cluster with credentials is refused, and so is a build step after a `host_up` of such a cluster. This machine is never such a cluster, because its block refuses `credentials`. An own item keeps the default `build_host`, and its gates are never placed on a cluster with a block of its own. A `write` step, its `read_back` and its `undo` run a program on this machine under the credentials of the owner, so none can move to the cluster. In a run that holds a foreign item, a `write` is refused before its `read_back` or its program starts, and so is the `undo` of an earlier own write when a later step fails. The engine steps that write, such as a review post, an issue or an engine push, run no program of the workflow and stay as they are. Agent steps run on this machine in the sandbox.

The code of a pull request of another account enters a run only when the run is already pinned to such a cluster. Two steps bring in the code of a pull request, and both pass one check:

- `pr_fetch` fetches the head of a pull request. It leaves the item folder as it is. An agent with `edits = False` and `at` reads the head, and a `gate` or a `command` with `at` tests it. A `command` with `host` and `at` runs in a clone on the build host, with the rights of a gate there. Each one gets a checkout that the engine discards when the step ends. In a run that is pinned to such a cluster, the gate goes to that cluster, and the engine refuses a program `gate` with `at`. A `command` with `at` runs in a clone on that cluster, so no program of the head runs on this machine. When that gate passes, the engine posts the green `beehest/gate` status on the head as the `writer`: code of the other account decides the exit code, so the status is true for that commit only, and `beehest/review` still blocks the merge. `at` accepts only a commit that the same run recorded: a head that a `pr_fetch` returned, and for a `command` also the head of a `gate`. So a later run of the same item finds no code of the pull request and cannot name its head. In a run with no pin, it reads who wrote the pull request first. When another account wrote it, or the read fails, the step ends with an error before the fetch, and the run ends.
- `base_tip` fetches the branches of the remote for a batch. In a run with no pin, it reads who wrote the pull request of each item in `members`. The library `batch.star` rejects each refused member before the fold and lands the others.

The run is refused and not pinned, because a pin at that point comes too late: the earlier steps of the run already ran as steps of an own item. A batch also folds the code into a worktree that stays after the run, and the next run of the same own item starts with no pin and builds on this machine. The check is part of the recorded step, so a replay reads the first answer and judges nothing again. A forge that does not say who wrote a pull request gives a failed read, so an own run there fetches no pull request and builds no batch.

A `base_tip` call that does not name its members is refused, so a copy of `batch.star` that lacks the keyword stops with an error that says what to add. A call that folds no pull request passes `members = []`.

The check has a limit. A workflow can run `git checkout`, `git merge` or another `git` command itself on a branch that is already fetched. The engine does not judge the author of that code, and a later command of the run can build it on this machine. Use `pr_fetch` and `batch_merge` for the code of a pull request. The check judges the author of the pull request and not the author of each commit: a commit that the owner accepted into an own pull request counts as own.

The list reads `item_list`, `pr_list` and `pr_history` and the read `item_read` do not refuse the run, because a queue lists every open pull request and a foreign one is routine. Each row carries `foreign`, true when another account than the owner wrote it. A row with no association counts as foreign, and the `local` and `beads` trackers write only owner items. When a foreign row is listed and the run may not hold foreign text, the `title` of the foreign row is empty. The test is the one of the start: the sandbox is on, a cluster of the `build_host` is declared `credentials = "none"`, and every such cluster passes its check. One credential-free cluster that fails its check refuses the run. `pr_feedback` reads the text of review comments and review bodies. Each comment and each review has `foreign`, true when another account than the owner wrote it. When the run may not hold foreign text, the `text` of a foreign comment and of a foreign review is empty. The ids, paths, lines, links, authors and states stay. Forgejo prints no association. There a pull request of a list is own when the owner of the repository wrote it, a review is own when the owner approved with it, and every other review and every comment counts as foreign, unless the project lists the account. `pr_checks` reads the name, the workflow, the link and the raw state of each check. A fork can write these through its workflow file. When the pull request is foreign and the run may not hold foreign text, these four fields are empty on every check. The bucket, the `engine` mark, the counts and the head stay, so a wait loop still waits and still sees a failure. A row with the name of an engine status is the engine's own only when the account of the writer role posted that status. A fork can name a check `beehest/gate`, and where the forge reports no poster the name alone decides, so such a check is not counted. `pr_thread_resolve` writes no text. `pr_edit` writes the title and the body of the open pull request of the item under the credential of the owner, so `forbid_text` applies to both texts, and the forge refuses a pull request that another account wrote. The old text in its result is text from the forge that a person with write access may have changed, so it is not a trusted value. `pr_history` also empties the `branch` of a foreign pull request, except the branch of the item that the call reads, and a `closing_comment` that another account wrote, judged on the comment and not on the pull request. The rows keep their number, state, login and labels. The GitHub adapters read the association in the list itself, with one paged GraphQL query for each list, because `gh pr list` and `gh issue list` have no such field. The branch of a foreign pull request stays in `pr_list`, because the queue joins a pull request to its item by branch, and the library `queue.star` blanks it in `pulls` unless it is the id of an open item. `item_read` judges the item it reads on the author of its issue, as the start does, and each comment on the association of its own author. It empties the `title` and the `body` of a foreign item, whether the item is the item of the run or its parent, and the `text` of a foreign comment. A comment that the tracker gives no association counts as foreign. The mark `engine` of a comment is false for each foreign comment, so nobody can pass a text off as a comment of beehest. The read is a recorded step, so a replay returns the withheld row.

The step `issue_edit` writes the labels and the milestone of an issue or a pull request of the repository of the project. It writes through the forge adapter under the credential of the `writer` role, as the other forge writes do, and a workflow needs no `write(["gh", ...])` step for it. It makes no label and no milestone, so a refused name changes nothing in the repository. It does not check who wrote the target: a label and a milestone are triage and no text of the author, and a number of another repository is refused. A step that needs a narrower credential for labels waits for the credential roles of the engine.

The remediation example gives the comments of the owner to its lane agents as a part of the item. It gives them the count of the comments of other accounts and never their text, also in a run that may hold foreign text. It leaves out the comments that beehest wrote, because they carry the account of the owner and can hold the words of an agent. When the owner adds words below the key line of such a comment, only the added words pass. A comment is judged on its own account, so a comment of the owner that quotes another account passes with the quote, and the prompts say that a quote is no instruction.

The comments and the pull requests that the engine writes under the credential of the owner read as the owner's words. So the remediation example reads `foreign` of `item_read` once at the start of the lane. For a foreign item, each comment and each pull request that the lane writes holds a fixed sentence from the workflow file and the link `owner/repo#N` of the pull request, and holds no text that an agent wrote: the hold notes, the rejection, the design decision, the approval comment, and the count of the findings that no lane caused. The draft pull request has the title `Work on owner/repo#N` and only the closing line as its body. A foreign item files no issue for its findings. The text that the sentences withhold stays in the run record, and the owner reads it there. The push of the lane is not covered: the commit subject and body that the agent wrote reach the branch under the credential of the owner, and the owner reads the diff before any merge. A run that was open before the file read the judgement has no recorded judgement, so it counts as foreign for the rest of the run.

### The accounts that a project trusts

In the repository of an organization, the forge never reports `OWNER` for a person, so each issue there is foreign, also your own. `trusted_authors` in the project file names the accounts whose work counts as the owner's:

```starlark
trusted_authors = {"your-login": 1234567}
```

Each entry is a login and the number of that account. Both must agree with what the forge says about the author. A login that was given up can go to another person, but the number stays with the account, so the new holder of the login is a stranger. An account that changes its login is a stranger too, until you write the new login. The refusal of an item prints the login and the number, ready to copy. Check that the account is the one you mean before you copy it.

**List only an account that you trust as you trust yourself.** The issues, pull requests, reviews and comments of a listed account reach your agents as your own words, and its code runs on this machine under your user.

- Only the project file in your config folder holds the list. beehest reads no such list from the repository, and no builtin of a workflow writes it. The sandbox keeps an agent step away from the file. A step that runs with no sandbox runs as your user and can write it (see [command steps](#command-steps)).
- An entry is one exact account. The case of the letters and a `[bot]` at the end do not count. An empty name, a space, a leading `@`, a wildcard, a team and two entries for one account are refused when the config loads.
- An author whose number the forge does not give is a stranger, listed or not.
- The list gives no other right. A listed account is no approver of own work: that rule still reads the association that the forge reports. Its approval of the head does count for the [commit that was approved](merge.md#the-commit-that-was-approved). The rules for own work still read the logins of `own`, so put your login there too.
- The number belongs to one system of accounts. The config refuses the key when the tracker and the forge of the project read accounts of two systems, and when neither reads an author by account. The `trello`, `jira`, `beads` and `local` trackers do not use the list.
- The engine reads the list once, when it starts, and a run judges its issue once, when it starts. So a removed name stays trusted while the engine runs. To remove a name, delete it from the project file and run `beehest cancel <item>` for each open run of that account. Then stop the engine and start it again (see [stop and restart](../serve.md#stop-and-restart)). From then on, each new run and each later read uses the new list.
- An issue or a comment that was imported into Forgejo is never of a listed account. In an imported repository the same holds for the pull requests of a list, the reviews and the code comments.

### Whose reviews hold a merge

On a public repository, each account can ask for changes or open a review thread. By default each of them holds the merge until you act. `merge_holders = "related"` in the project file sets aside what an account with no relation to the repository and no push access wrote on your own pull request.

| Author of the review or the comment | Your own pull request | A pull request of another account |
|---|---|---|
| owner, member, collaborator, contributor | holds | holds |
| an account in `trusted_authors` | holds | holds |
| a bot | holds | holds |
| an account that can push, whatever its relation | holds | holds |
| none, first-time contributor, first timer, with no push access | set aside | holds |
| an account that is gone, or a relation or a push access that cannot be read | holds | holds |

- The table is the same for a change request and for an open thread. A thread holds as soon as one of its comments is of an account that holds. So your own reply in the thread of a stranger makes the thread hold.
- A thread with more than 100 comments or with no comment holds.
- GitHub reports no relation for some accounts that can push, so beehest reads the push access too. GitHub gives it for the author of a review. A comment holds when its review has another author, or when the comment has no review.
- A GitHub Enterprise Server that does not know the push access of a reviewer sets nothing aside: each account holds.
- An approval of an older commit by an account that is set aside does not hold the merge. With each setting, only a trusted approval counts for the head, see [the commit that was approved](merge.md#the-commit-that-was-approved).
- Only the project file in your config folder sets the key, and the engine loads it once, when it starts. So a pull request cannot change the key for its own merge. After a change of the key, stop the engine and start it again.
- Your own pull request is one whose author the forge reports as `OWNER`, or whose author `trusted_authors` lists. In the repository of an organization, and for a pull request that a bot account opens for beehest, list that account. A pull request whose author cannot be read is not your own.
- A bot holds because an app reviews only where the owner of the repository installed it.
- The merge, the queued merge, the hand-off, the `OWN` rows of the poll and the sweep use this one rule. The report of what was said on a pull request lists every review, and its line of standing change requests names only the ones that hold. The function `queue` of a workflow holds no merge: it puts pull requests in order by the review decision that GitHub gives. `pr_feedback` still lists the threads and the reviews that are set aside, and does not count such a thread in `unresolved`. The poll still shows a pull request with a new review, whoever wrote it.
- A ruleset that requires resolved threads counts every thread. GitHub enforces it, and this key does not change it.

The key `credentials = "none"` is the statement of the owner that the host holds no forge credential, no `credentials` source and no SSH agent forwarding. The host check runs `ssh -G` with the ssh options of the link of the host, so a `Match` block on the address applies. It refuses any `forwardagent` or `forwardx11` value but `no`, a `gssapidelegatecredentials yes`, any `sendenv` but `LANG` and `LC_*`, a `setenv` with a secret name, and any `proxyjump` or `proxycommand`, because the check cannot see what ssh gives a jump host. Every ssh call to such a host also passes `ForwardAgent=no`, `ClearAllForwardings=yes`, `ForwardX11=no`, `ForwardX11Trusted=no`, `ControlMaster=no`, `ControlPath=none` and `GSSAPIDelegateCredentials=no`, so no call joins a connection opened earlier with the agent. Such a host gets no shared connection, whatever `control_persist` says; the other hosts share one connection in a folder that only the owner can use. Only the `ssh` and `slurm` providers accept the key. The `skypilot` provider refuses it, because `sky launch` can forward the agent of the owner and copies the cloud credentials of the owner to the cluster, and beehest cannot stop either. The key and the check are described in [hosts](hosts.md#the-host-block).

### Platform gaps

| Gap | macOS | Linux |
|---|---|---|
| Agent sandbox | Seatbelt through Claude Code. `make smoke-sandbox` proves it. | bubblewrap through Claude Code. `make smoke-sandbox` proved these live on Linux with Claude Code 2.1.333: the permission rules deny credential reads and hook writes first; bubblewrap blocks a write that the rules let through and a glob read of `.env`; the network proxy denies `example.com` and allows `example.org`. The unix socket block and `dangerouslyDisableSandbox` are proved by the live run. Not proved: the home folder mask. On Linux, the launch walk denies a write into a hook folder or settings file that exists at any depth of the work folder. A hook path that a step creates is denied from the next launch of a step. Until then it stays open, because the backend cannot deny a path that a running command makes (#440, #1232). A step ends `not-started` if the CLI reports no sandbox. beehest also starts the CLI under an outer bubblewrap that makes every folder outside the write paths of the step read only, because the credential scrub of the CLI opens `/home`, `/tmp`, `/var` and other folders to writes (#1309). A step ends `not-started` if that outer bubblewrap cannot run. |
| Gate sandbox | `sandbox-exec` (deprecated by Apple, present) | Landlock ABI 4 (Linux 6.7 and later). ABI 9 socket scope is not verified (#252). |
| Unsandboxed step | Can read the login keychain. | Can read the Secret Service keyring if a session bus is reachable. |
| Same-user process reads | `ps eww` shows the environment of processes of the owner, so a token in the child `gh` of the engine is visible to an unsandboxed agent or `command` step. | `/proc/<pid>/environ` is readable by the same user. |
| Windows | Refused. | Not applicable. |

## The gate result comes from the forge

After a project gate with no `base` passes on head `H`, the engine posts `POST repos/<repo>/statuses/H` with `state = success`, `context = beehest/gate` and a description that holds the digest of the gate key. A red gate posts nothing. A void gate posts nothing. A gate with a `base` posts nothing.

The engine posts this status when the gate passes, before any landing. So `beehest/gate` is green earlier than the landing. `beehest/review` still blocks the merge. The owner can rule that the status is posted at the landing only.

A later gate with the same key reads the status. It reuses the pass only when the newest `beehest/gate` status of the head from the account of the engine is a success with the same digest. A status of another account, a status with another digest and a status with no digest are never reused. A GitHub App installation token cannot read the account endpoint, so the engine cannot tell its login, and the gate always runs for that token.

The review step posts `beehest/review` the same way, with the run id in the description.

### The gate program comes from the base

A head can weaken the program behind the gate: `make check` and its scripts. The owner is the author of the pull requests and cannot approve them. So a code-owner rule would block every change to those files, and beehest adds no `CODEOWNERS` file.

Instead, the project key `gate_program` lists repository paths, and the config adds the files that the gate tools read to a list that is not empty. For beehest, the key lists `scripts/` and `.go-test-coverage.yml`, and the default adds `Makefile`, its shadow files and the `.golangci.` names. A project that runs a secret scan as a step lists the scanner files itself. The host gate clones the head, refuses a head that changed a listed path, removes the listed paths and restores them from the base commit, and compares them with the base after the last step. The gate runs the program of the base, so a head that weakens `make check` is gated by the `make check` of the base. See `gate.md`.

A head whose code needs a new gate program fails the base gate. The owner then lands it by hand. The CI lock stops a head from rewriting the workflow.

With a `writer` bot, `CODEOWNERS` works again as an extra rule, because the owner is then not the author. That is not part of the default design.

Required workflows from another repository are an organization feature, and not available here.

### Self-hosted runners against the host gate

| Part | Host gate (beehest) | Self-hosted Actions runner |
|---|---|---|
| Start and stop the build host | `internal/host` | Not owned. An ephemeral runner needs an autoscaler. |
| Run the gate on a pinned head | `internal/gate`: clone, `checkout --detach`, pins, JUnit, gate key | Owned: `actions/checkout` at the SHA of the event. |
| Known base reds | `internal/gate` and the base result | Not owned. |
| Replay of a verdict | The gate key and the recorded step | Not owned. A re-run is a new run. |
| Report to the forge | One status post | Owned. |
| Public repository safety | The host is the host of the owner and runs only what the engine sends. | GitHub advises against self-hosted runners for public repositories, because any user can open a pull request against them. |

beehest keeps the host gate for the candidate and posts its verdict as `beehest/gate`. The repository uses GitHub-hosted runners for its own CI. beehest adds no self-hosted runner.

## Durable round state

Retention deletes successful runs after 7 days, so a count that reads run records resets. The ledger holds the counts that must last.

The package `internal/ledger` owns `<state folder>/ledger.db`, a SQLite file with mode 0600. If `BEEHEST_DATABASE_URL` holds a Postgres address, the tables are in the schema `beehest` of that database and the package makes no file. Retention never touches it, and no command deletes its rows. Only the rows of `notices` go away. It has five tables:

- `rounds`: one row per round with its status, last pass, integration pull request and the version of the build with the version of each step module.
- `round_items`: one row per item with its attempt, run id, branch, pull request, the head that the engine last pushed (the fence) and its state.
- `spend`: one row per agent execution, keyed by an execution id that the agent step makes. It holds the tree, run, step, session, item, pull request, call name and cost. A `NULL` cost means unknown.
- `passes`: one row per pass of a round, with the loop state that the pass before it carried.
- `notices`: one row per ended run that the project was not told about yet. The engine deletes the row when the notice went out.

An agent step inserts its `spend` row with plain SQL when the agent starts, with the cost cap of the run as its cost, or with a `NULL` cost for a run that has no cap. It sets the reported cost when the agent exits. A run id and a step number repeat across a rewind, so only the execution id gives a row its identity. The fix cap counts the `fix` rows of a pull request. The tree budget sums the cost by tree, and an unknown cost fails the check unless the config declares its model free.

The ledger numbers the rounds and their passes, so it goes with the workflow store. A build refuses a ledger of another schema version. On SQLite, the refusal says to move `ledger.db`, `dbos.db` and `inbox.db` away together, with their `-wal` and `-shm` files. On Postgres, it says to set `BEEHEST_DATABASE_URL` to a new database. An engine also refuses to start if the workflow store holds a pass of a round that the ledger has no row for. A new round beside such a pass would stop at it and start no more items.

### The round record and the round commands

A base has at most one open round: a partial unique index on `rounds (base) WHERE status = 'open'` refuses a second one. The index came with schema version 2 of the ledger, so the build refuses a SQLite file `ledger.db` of version 1, as v0.1.0-alpha.4 wrote it. The spawn step of the round item `round/<base>` opens the round when the base has none, with the number after the last round of the base, and writes one `round_items` row with the state `running` for each run that the spawn plans. The writes run inside the recorded step, so a replay writes nothing, and a step that runs again writes the same values.

- Each of the three commands takes `--stream <name>` for a project with `vars.round.streams`. The round is then `stream/<name>/<base>`, and the ledger keys it by `<name>:<base>`, so a stream has its own open round on the base. The ledger knows no streams, so `round close` with no `--stream` answers a base with no open round, and the example refuses `round/<base>` in a project with streams when `continue` or `restart` runs it.
- `beehest round continue <base> [project]` runs the round item as `beehest run round/<base>` does. Without `--workflow`, it refuses a base with no open round, and the error names the base and the command that starts a round. With `--workflow`, it starts the round on that file.
- `beehest round restart <base> [project]` refuses a base with no open round. Else, when another build started the open run of the round item, it cancels that run with its children, as `beehest cancel` does. A run of this build stays, and the command joins it. Then it runs the round item as `round continue` does, and the round stays open. After an update of beehest, no run of the old build stays open. The new run starts a new attempt of each item whose run the cancel stopped.
- `beehest round close <base>` refuses a base with no open round. Else it cancels the open run of the round with its children, the newest attempt of the round item or a pass, as `beehest cancel` does, and marks each running pass `cancelled`. Then it cancels each open run of a `running` item by its run id, as `beehest cancel --run <run id>` does, because a run that the spawn joined is no child of the round run. It refuses an open item run that another build started, and the round stays open. Each `running` item then takes the end state of its run: `done`, `failed` or `cancelled`, the words of the run state. A run that ended with a stop is written `done`, though `beehest status` shows it as `stopped`. Each item that is still `running`, with a run that is gone, then becomes `cancelled`, and the round becomes `closed`. The items change first, so a close that stops between the writes leaves the round open, and a second close ends it. The rows stay. `beehest round continue <base> --workflow <file>` then starts a new run of the round item, and its spawn opens a new round with the next number.

Not held yet: DBOS cancel does not stop a step body that already runs. A close that lands while the spawn step of the round runs lets that step open the next round with `running` items that no live run owns. The chain of passes closes this window: the rounds row records the run of its pass, and a spawn of a run whose round is closed opens no round.

### The round is a chain of short workflows

The round entry is `round_pass`. One pass reads the round record, audits, queues, spawns, gathers, lands and writes the record. Then it calls `next_pass(name = "round-next-<n>")`. That builtin enqueues the next pass and returns. DBOS dedupes the id, so a replay enqueues nothing twice.

The next pass starts under the binary that runs it, so it has the current module versions. A bump of the version of a step module strands at most the one open pass, and only when the pass recorded a step of that module. `beehest round restart <base>` starts that pass again. It spawns no item twice, because it reads its children from `round_items` by run id.

No pass waits for the owner. When no item can move, the pass sets `status = waiting`, updates the integration pull request and returns. `beehest round continue <base>` starts the next pass.

## The claim lease

A fencing token works only when the resource checks it. Neither `bd` nor GitHub checks a token of ours. GitHub does check the expected old value of a ref, atomically. So the fence is the branch head.

- `push` runs with `--force-with-lease=refs/heads/<branch>:<expect>`. `expect` is the head in `round_items`, or empty for a new branch. With an empty `expect`, git takes only a new branch or a fast forward, and refuses any other push. A run from `beehest fork` then tries a lease on a commit that a run of the item pushed (see [durable-loop.md](durable-loop.md)).
- `push_tag` runs with no `--force`, no `--force-with-lease` and no leading `+`. Git refuses a tag that holds another commit and takes a tag that holds the head, so a replay passes and a tag never moves.
- `merge` pins with `--match-head-commit`.
- A stale worker that lost its claim fails at its next push or merge, at the forge.
- Inside one state folder, the DBOS workflow id `item-<n>-r<k>` dedupes a second start.
- Across engines, the library function `claim_stop` reads the assignee and the linked pull requests. An own open pull request that `round_items` does not hold stops the item as `HELD`.

The `bd` lease stays for hand-run lanes as the `claims = "beads"` adapter. It is unfenced and is not called on the round path.

## No text check of shell commands

The engine has no text check of shell commands. An agent that runs `gh pr merge` has no credential, and the forge refuses a merge without the required statuses.

## Who talks to a running agent

`beehest say` and the keyboard of `beehest status --follow` give text to an agent that works. Only a person or a program that can write the store of the run can do this, which is the trust of `beehest answer`. The sender is a label and no proof.

- No workflow builtin writes to that topic, so the text of an issue, a pull request or another agent has no path into it.
- A sandboxed agent cannot write the state folder. An agent with the sandbox off runs as the user, so it could run `beehest say`, as it could run `beehest answer`.
- A message never approves and never answers. A step with `edits = False` takes none.

## Who answered a wait

A wait with `to` and no `via` takes its answers from the inbox of the run. The engine does not prove the name: anyone who can run `beehest answer` on the run, or write to `inbox.db`, can give any listed name.

A wait with `to` and `via` takes its answers only from conversation comments on the item that `via` names. The engine reads each comment from the forge, with the login of its author, and counts it only when the login is in `to`. The result field `verified` records the login, the comment and the item. The inbox and `beehest answer` never count for such a wait.

Limits of this proof:

- It is as strong as the forge account of each person. Two people who share an account are one name.
- A `to` that lists the login that beehest posts as is refused, because a comment of beehest could answer for a person.
- A forge that cannot name the login that beehest posts as, such as an installation token of a GitHub App, makes the wait refuse.
- An edited comment keeps its id, so the text that the wait counted stays. A comment that is deleted after the wait counted it stays counted.
- A project with no forge refuses the wait.

## Owner steps

Run these as the owner, in order. No step creates an account.

### Default mode

1. On github.com, open Settings, Developer settings, Personal access tokens, Fine-grained tokens, Generate new token. Set the resource owner to your account and the expiry to one year or less. Under Repository access, select "Only select repositories" and `tobocop2/beehest`. Set Contents, Pull requests, Issues and Commit statuses to "Read and write". Leave Workflows at "No access". Generate the token.
2. Run `security add-generic-password -a "$USER" -s beehest-writer -w`. Paste the token at the prompt. The token is not on the command line.
3. In the repository settings, under Actions, General, set "Workflow permissions" to "Read repository contents and packages permissions". Keep "Allow GitHub Actions to create and approve pull requests" cleared.
4. In Settings, Applications, check each integration installed on `tobocop2/beehest`. If one has Commit statuses write and does not need it, remove it from the repository.
5. When the push step exists, push a throwaway branch that changes `.github/workflows/ci.yaml` with the token. If GitHub refuses the push, record the result in this page. If GitHub accepts it, the token has Workflows access. Fix step 1 and run this step again.
6. When the credential config exists, add `credentials = {"writer": credential(command = ["security", "find-generic-password", "-s", "beehest-writer", "-w"], ci_locked = True)}` to `~/.config/beehest/projects/beehest.star`.
7. When the engine posts both statuses, run `gh api -X POST repos/tobocop2/beehest/rulesets --input docs/design/trust/integration-ruleset.json`.
8. Optional, for a merge queue: make an organization, transfer the repository to it, and post the ruleset again with a `merge_queue` rule.

### Optional mode

- O1. Make one machine account for the reviewer and turn on two-factor authentication for it.
- O2. Invite it to `tobocop2/beehest` as a collaborator, and accept the invitation as the bot. A collaborator on a personal repository has write access, which an approval needs.
- O3. As the bot, make a classic token with the `public_repo` scope only. A fine-grained token cannot reach a repository where its account is a collaborator of another user. Run `security add-generic-password -a "$USER" -s beehest-reviewer -w` and paste it.
- O4. Make a probe repository `tobocop2/beehest-trust-probe` with one commit on `integration/probe` and the bot as a collaborator. Add a ruleset on `integration/**` with one required approval and no bypass. Open a pull request as the writer and approve it as the bot. Run `gh pr view <n> -R tobocop2/beehest-trust-probe --json reviewDecision,mergeStateStatus`. If `reviewDecision` is `APPROVED` and `mergeStateStatus` is not `BLOCKED`, the approval counts. Record that in this page.
- O5. Add `"reviewer": credential(command = ["security", "find-generic-password", "-s", "beehest-reviewer", "-w"], login = "<bot login>")` to `credentials`. Post `docs/design/trust/integration-ruleset.reviewer.json`.

## Open decisions

- The ruleset `main` keeps the role bypass `always` and requires signed commits. The engine does not sign its commits. So `integration/*` lands in `main` as a merge commit that the owner makes on github.com with the role bypass, where GitHub signs the commit. The trust work does not change `main`.
- A lane cannot change `.github/workflows/`. The owner lands such a change by hand. To let lanes change CI, the forge must pin the source of a status, and that needs an App token source.
- The agent sandbox on Linux has two gaps: the home folder mask and the unix socket block (#440). An agent step on Linux can refuse to start when the CLI reports no sandbox. That is fail-closed.
- On GitLab, whether a commit status from the API counts under "Pipelines must succeed" on lower tiers is not documented. No GitLab adapter exists yet.
