# Packages and layers

Part of the [beehest architecture](../architecture.md).

This part describes the Go packages, the layers they sit on, the composition root that builds them, and the adapters that a project selects.

## Packages and layers

A package imports its own layer and lower layers. `depguard` in `.golangci.yml` fails an upward import. It also fails a package that is not on a layer list.

The diagram shows each package and its imports of other beehest packages. A solid box is a package that exists. A dashed box is a package that a later milestone adds.

```mermaid
flowchart TD
    main["cmd/beehest<br/>composition root"]

    subgraph L4["Layer 4: surfaces"]
        cli["cli<br/>cobra commands"]
        tui["tui<br/>Bubble Tea dashboard"]:::planned
    end

    subgraph L3["Layer 3: durable orchestration"]
        step["step<br/>step module contract"]
        mutation["mutation<br/>module of the mutation slot class"]
        flow["flow<br/>DBOS workflow per item"]
        stubgen["stubgen<br/>stubs and lists of the builtins"]
    end

    subgraph L2["Layer 2: round policy"]
        claim["claim<br/>claim policy"]
        check["check/shell<br/>CI step screen"]
        ci["ci · ci/githubactions<br/>gate steps from CI files"]
        policy["batch · gate · landing · pool · preflight · review · merge<br/>lane policy"]
    end

    subgraph L1["Layer 1: adapters"]
        store["store<br/>bd and gh issues"]
        forge["forge<br/>gh pull requests"]
        agent["agent<br/>agent CLI contract and runner"]
        claude["agent/claude<br/>Claude Code adapter"]
        beads["store/beads<br/>bd adapter"]
        ghissues["store/github<br/>gh issues adapter"]
        ghforge["forge/github<br/>gh adapter"]
        proc["proc<br/>command runner"]
        inbox["inbox<br/>messages to the runs"]
        host["host<br/>build host contract and guards"]
        skypilot["host/skypilot<br/>SkyPilot adapter"]
        slurm["host/slurm<br/>Slurm adapter"]
        sshhost["host/ssh<br/>systemd user unit adapter"]
        link["host/link<br/>ssh command line"]
        jobwait["host/jobwait<br/>wait states"]
        program["host/program<br/>command programs and host jobs"]
        sandbox["sandbox<br/>enforcer contract, allow-list proxy, Landlock enforcer"]
        credential["credential<br/>forge token loader, role environment, start probe"]
        reach["proc/gitexec/reach<br/>the git runner of a call that reaches a remote"]
        worktree["proc/gitexec/worktree<br/>finds the git worktree of an item, fetches into its clone, pushes a head from its lane, and reads the git of the gate, merge, owner command and sandbox plan"]
        gitreads["sandbox/gitreads<br/>the enforcer and the read set of a confined git: upload-pack helper, developer folder, git libraries"]
    end

    subgraph L0["Layer 0: foundation"]
        config["config<br/>settings and state folder"]
        model["model<br/>types, enums, contracts"]
        lockfile["lockfile<br/>file lock opener"]
        atomicfile["atomicfile<br/>whole-file writes"]
        fstree["fstree<br/>removes a tree with read-only folders, reads regular files"]
        gotelemetry["gotelemetry<br/>turns go telemetry off in a home folder"]
        closing["closing<br/>reads the closing keywords of a text"]
        exectest["exectest<br/>writes the programs that tests start, and ends what a killed test leaves"]
        ifacetest["ifacetest<br/>lists the methods of an interface from its source"]
        ghcontract["ghcontract<br/>the fields and flags of the pinned gh, and the refusal text of gh"]
        schema["schema<br/>compiles a JSON Schema that names no address, and checks a JSON value against it"]
    end

    main --> cli
    main --> config
    main --> store
    main --> forge
    main --> proc
    cli --> config
    forge --> proc
    host --> proc
    host --> model
    main --> skypilot
    skypilot --> host
    slurm --> host
    main --> slurm
    main --> sshhost
    sshhost --> host
    skypilot --> link
    slurm --> link
    slurm --> jobwait
    sshhost --> link
    sshhost --> jobwait
    skypilot --> config
    slurm --> config
    sshhost --> config
    link --> proc
    jobwait --> host
    program --> host
    program --> proc
    program --> model
    program --> config
    program --> worktree
    main --> program
    agent --> proc
    claude --> agent
    main --> claude
    main --> beads
    main --> ghissues
    main --> ghforge
    beads --> store
    beads --> config
    ghissues --> store
    ghforge --> forge
    config --> model
    proc --> model
    credential --> proc
    credential --> model
    ghforge --> credential
    main --> credential
    reach --> credential
    reach --> proc
    main --> reach
    worktree --> model
    worktree --> config
    worktree --> forge
    worktree --> agent
    worktree --> proc
    worktree --> fstree
    worktree --> lockfile
    main --> worktree
    gitreads --> model
    gitreads --> proc
    gitreads --> sandbox
    main --> gitreads
    store --> model
    store --> lockfile
    forge --> model
    agent --> model
    claim --> model
    check --> model
    ci --> check
    cli --> model
    cli --> ci
    main --> ci

    main --> flow
    cli --> flow
    cli --> stubgen
    inbox --> config
    inbox --> proc
    inbox --> store
    flow --> agent
    flow --> inbox
    flow --> config
    flow --> proc
    flow --> model
    flow --> lockfile
    flow --> step
    main --> step
    main --> mutation
    mutation --> step
    stubgen --> step
    step --> model

    tui -.-> flow
    flow -.-> claim
    flow -.-> policy
    flow -.-> later
    policy --> model
    policy --> config

    classDef planned stroke-dasharray: 5 5,color:#888
```

### The model package

Every package imports `model`. `model` imports no beehest package.

### Processes and git

Only `proc` starts a process. `forge` and `agent` call it. `store` reaches it through the runner that the composition root passes in.

`proc/gitexec` is the one place that names the git program. Every git call in a tree that beehest manages runs with `core.hooksPath` set to the null device, so a hook in the tree never runs as the owner. The name of the git program sits in `proc/gitexec/internal/gitbin`, which only `proc/gitexec` and the packages below it import. `proc/gitexec` also confines each local call: `cmd/beehest` gives it a `Guard`, which holds the git program and the enforcer that `sandbox/gitreads` found once for the run of the program. A runner with no guard refuses each local call. `proc/gitexec` imports `sandbox` and `sandbox/gitreads`, and no package of `sandbox` imports `proc/gitexec` except `sandbox/gaterun`. The hooks setting is one constant of `model` (`GitHooksOff`), because the gate program of layer 2 writes it into a job and layer 2 does not import layer 1. Code outside that tree gets the local runner from `gitexec.New`, or a runner from `proc/gitexec/reach`, and no exported name of `gitexec` builds any other git runner. A caller that runs git through a runner of its own, such as the bank push of a host, builds its arguments with `gitexec.HooksOff`, so the hooks setting has one builder. The compiler cannot refuse a string, so a runner built with a `"git"` literal, with `model.ToolGit` or with `exec.Command` still compiles. A source test in `gitexec` fails on the first two as a runner `Binary`, in `NewExecRunner`, in `GroupCommand` and in `exec.Command`, also when a variable or a constant of the same folder holds the name. Review catches any other route, such as a path from `proc.LookPath`. The copy of a head in `sandbox/gitreads` finds the path of git with `proc.LookPath`, because the sandbox needs the file path to build the read set of upload-pack. `reach` is the one place that builds a git runner that reaches a remote. Its runner type sits in `reach/internal/remote`, which no other package can import. `reach.Runner` picks the writer for a project with credentials and the owner for a project without.

#### A git read whose output stays open

When git ends, the runner waits one second for the end of its output. If another process still holds the output pipe after that second, the output can be incomplete, so the call fails with the code `model.ExitOutputOpen` and with a text that says that git ended. The git runner in `gitbin` makes such a call once more, and drops the first output, only when all of these are true:

- Git ended with exit code 0.
- The caller marked the call as a read with `proc.WithReadOnly`. The runner does not guess it from the arguments. A call that writes has no mark and runs once.
- The run was not canceled, and the time limit of the call has not passed. The limit holds for both tries together.

Layer 2 does not import `proc`, so the reads of `landing` have no mark and run once.

### File locks and whole-file writes

File locks come from `github.com/gofrs/flock`. `flow`, `merge`, `store` and `worktree` open every lock through `lockfile.Open`, a layer 0 package. It opens the file for reading and writing, so a folder or a read-only file of that name is refused and not locked. `store` holds the lock of a shared item key, one file for each key in the state folder.

`flow` and `merge` write the owner token file and the saved check logs through `atomicfile.Write`, a layer 0 package. It writes a temporary file in the same folder, syncs it and renames it over the target. It sets the mode every time.

`agent` removes the temporary folder of a sandboxed run, and `cmd/beehest` removes the copy of a gate, through `fstree.Remove`, a layer 0 package. When a plain removal fails, it gives the owner write rights on every folder and tries again, because the Go command extracts its module cache read-only.

### The step contract

`step` sits between policy and the engine. It imports layers 0 to 2 (`model` and `workflow`) and never imports `flow` or DBOS. A module is a plain value: a name, its builtins and the step kinds that it records. A builtin has a name, a signature, its result fields, the keyword that exempts it from the repository check, and a call.

The composition root builds the list of modules and passes it to `flow.NewEngine` in `flow.Options`. The engine builds its builtin map, its table of step kinds and its tables of signatures and results from that list. Two modules that name the same builtin or the same step kind are a start error.

The engine names no slot class. A module declares the classes it owns in `Commands`, with the answer of each class in a dry run. The module `mutation` owns the class `mutation`. It answers a dry run with a whole mutation log, so the dry run passes the mutation step of the example. It also owns the parser of the counts line: its `Line` gives the four numbers of a whole log to the step line, and the engine reads no log. Two modules that own one class are a start error. No module can own `default`, the class of a host job that names none, or `gate`, the class of the gates. A class name that does not match the pattern of a `host.slots` name is a start error too.

A class can also declare a `Line`: the extra fields that the step line of a command call in the class shows. The `Line` names each field and its kind (integer, text or boolean) in print order, and gives a function that reads the recorded output of one step. The engine records the slot class of a command call in the record of the step. The step view reads the registry, finds the `Line` of the class, and checks that the fields it returns match the declaration. The check refuses a `Line` with no field, a repeated name, and a name that the core step line already prints. An output that the `Line` cannot read, or whose fields do not match, shows `output_unreadable` and no fields. A record with no class, from an older run, shows no fields.

Today one module, built inside `flow`, holds every builtin. A table in `flow` assigns each recorded step kind to its future module (core, agent, tracker, forge, land, gate, host, round or inbox), and each of the nine modules has a version of its recorded steps. The application version holds those nine versions after the build version, such as `+core23.agent22.tracker6.forge23.land18.gate12.host1.round11.inbox1`. `resume --on-this-build` compares only the modules whose kinds the run recorded, and always the inbox module. A stored version that ends in the old single version `+star30` stands for every module but the inbox module at version 1.

### Layer 2 interfaces

Layer 2 packages declare the small interfaces they need and do not import layer 1. For example, `claim` declares `Rows` and does not import `store`. The composition root builds the adapters and passes them into the layer 2 constructors.

## Composition root

`cmd/beehest/main.go` builds these once and passes them down as constructor arguments:

- the config,
- the logger,
- the adapters,
- the policy packages,
- the `flow` engine.

There is no package-level state, no lazy getter and no reset function. A test builds the same graph with fakes.

## Adapters

The tracker and the forge are adapters that a project selects.

### Contracts

The package `store` declares two contracts and the package `forge` declares one.

| Contract | Covers |
|---|---|
| `store.Tracker` | Items and parents |
| `store.ClaimRows` | The claim of each item |
| `forge.Forge` | Pull requests, reviews, threads and checks |

### Project keys

A project file selects each adapter with a key. Each key is optional.

| Key | Values | When missing |
|---|---|---|
| `tracker` | `local`, `beads` or `github` | `local` |
| `claims` | `local` or `beads` | `local` |
| `forge` | `github`, `forgejo` or `gitea` | The project has no forge |

`beehest check config` refuses each of these cases at the position of the key:

- `repo` is missing when `tracker` is `github`, or `forge` is `github`, `forgejo` or `gitea`. The refusal names each such adapter.
- The `beads` block is missing when `tracker` or `claims` is `beads`.
- A block is set for an adapter that the project does not choose.
- `source` is set and is not a git URL or an absolute path (a leading `~` expands).
- A path `source` is set without `build_host = "local"`. A remote host cannot read a path on this machine.

### The local tracker and claim store

The local tracker and the local claim store keep their rows in `local.db` in the state folder (`internal/store/local`). The state folder is where `BEEHEST_STATE_DIR` points. The file has mode 0600. If `BEEHEST_DATABASE_URL` holds a Postgres address, the rows are in the schema `beehest` of that database and the store makes no file.

On SQLite, the local claim store covers one state folder, on one machine. Two machines need beads.

### The inbox store

The package `inbox` holds the messages to the runs in `inbox.db` in the state folder, with mode 0600. If `BEEHEST_DATABASE_URL` holds a Postgres address, the rows are in the schema `beehest` of that database and the package makes no file. The first message makes the file, so a command that only reads makes none. The engine and the commands `answer`, `say` and `send` write to it at the same time. The package also wakes the waits of the engine for a new message. That part is ported from DBOS, and `LICENSE.dbos` holds its license. [The inbox of a run](durable-loop.md#the-inbox-of-a-run) says how a run takes a message.

| Command | Does |
|---|---|
| `beehest item add <project> <id> --title <title> --body-file <file>` | Files an open item |
| `beehest item edit <project> <id> [--title <title>] [--body-file <file>]` | Changes the title, the body or both of an item that is not closed |
| `beehest item list <project>` | Shows the open items |

A run reads the title and the body of its item in a recorded step at its start, and `main` and `finish` get that text. The next run reads the text that `item edit` wrote. A run that has read the item keeps that text, also after `beehest resume`, and `item edit` says so. A run from `beehest fork` keeps it too, unless `--from` names the step `item` or a step before it: that run reads the item again. Each `item_read` call is a recorded step of its own: a call that the run had not finished before the edit reads the new text. To give a failed or open run the new text, cancel it and run the item again.

These commands refuse a project whose tracker is not `local`. `beehest run <id>` refuses an id that the local project never added, and names the fix: `beehest item add`.

### Where the clone comes from

- A project with no `source` gets the clone from the forge.
- A project with `source` clones from `source` and never asks the forge. The gate of a build host reads the same URL.
- A project with no forge and no `source` has no repository.

### Projects with no repository

For a project with no forge and no `source`:

- `base_branch` and `gate` are optional.
- `test_report` is required only when `gate` is set. With `gate_steps`, at least one step sets `report`, and the config refuses `test_report`.
- `pin_file` is refused.
- `gate_program` is refused.

Each item gets a plain folder under the state folder that beehest makes. Release keeps the folder and beehest never deletes it, so the state folder grows with each item.

No step reads git there:

- An agent call records no start commit, and `rewrote` and `committed` are false.
- `pin` and `allow_paths` are refused.
- A cancel or a release with no engine running reads no git.
- The builtins `merge` and `preflight`, and a `gate` call with no `run`, refuse the project with a plain message.
- A `gate` call that names `run` runs its own program, reads no git, and records an empty `head` and an empty `tree`.

The owner can put a repository in the folder of an item, or a link to one. The engine then runs git there under the sandbox, for example to make the copy for a gate:

| Folder of the item | With the sandbox on |
|---|---|
| A repository, a linked worktree, a submodule, a repository with a separate git folder, a subfolder of a repository, or a link to one of these | Git runs. |
| A repository that reads the objects of another one (`objects/info/alternates`), a config with an `include.path` out of the repository, or a filter whose program the sandbox does not open | Beehest refuses before git runs, and the error names the setting. |

To use a folder of the second row, give the project a `source`, or set `sandbox = "off"`. With `sandbox = "off"`, git runs in each of these folders.

`beehest run` and `beehest check workflow --project <name>` refuse each such call for a project with no repository. `beehest run` refuses it before any step runs.

A project with a source or a forge still needs `base_branch`, and `gate` with `test_report` or `gate_steps` with a `report`. Any other call that needs a forge gets the error "no forge" (`forge.ErrNoForge`).

### Adapter names

`model.ParseTracker` and `model.ParseForge` check a name, as `ParseAgent` does. `beehest check config` refuses an unknown name.

`cmd/beehest/adapters.go` holds the one table from name to constructor. A test fails when the table and the name lists differ. No other package dispatches on an adapter name.

`beehest check config` builds only what the project names:

- A local tracker and a local claim store open no file in that check.
- A project that names beads, for the tracker or the claims, also runs `bd --version` through the command runner. It refuses a bd older than 1.3.2: "beehest needs bd 1.3.2 or newer for claims; found 0.56.1".
- A project that names no beads never starts `bd`.

Layer 2 packages keep small interfaces over the contracts, so a consumer never sees the whole `Tracker`.

### Conformance suites

Each contract has an exported conformance suite, in the style of `testing/fstest.TestFS`:

- `internal/store/storetest`
- `internal/forge/forgetest`
- `internal/agent/agenttest`

The suite runs against every adapter with a fake command line. It checks the claim row rules (for `ClaimRows`). It checks that every method returns an error when its command fails.

```mermaid
flowchart LR
    project["projects/&lt;name&gt;.star<br/>tracker = …<br/>claims = …<br/>forge = …<br/>source = …<br/>beads = beads(prefix = …)"]
    table["cmd/beehest/adapters.go<br/>name → constructor"]

    subgraph contracts["Contracts in store and forge"]
        Tracker
        Forge
        ClaimRows
    end

    beads["store/beads<br/>bd --json"]
    ghissues["store/github<br/>gh issues"]
    github["forge/github<br/>gh"]
    lease["store/beads claim rows<br/>bd 1.3.2 or newer"]
    localdb["store/local<br/>local.db in the state folder"]

    project --> table
    table -- "tracker = beads" --> beads
    table -- "tracker = github" --> ghissues
    table -- "tracker = local" --> localdb
    table -- "forge = github" --> github
    table -- "claims = beads" --> lease
    table -- "claims = local" --> localdb

    beads --> Tracker
    ghissues --> Tracker
    localdb --> Tracker
    github --> Forge
    lease --> ClaimRows
    localdb --> ClaimRows

    suite["storetest and forgetest<br/>conformance suites"] -. "runs against every adapter" .-> contracts
```
