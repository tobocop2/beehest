# One project profile. Make one file for each project, and call project() once in it.
# The arguments of project() are keyword arguments. An unknown argument is refused. build_host is optional; the default is local.
# tracker, claims and forge name the adapters of the project. Each one is optional.
# Name this file in `beehest run --project <name>`. The gate step runs `gate` for that project.

project(
    repo = "your-org/your-repo",   # owner/name; required when tracker or forge is "github"
    # source = "~/work/your-repo",  # a git URL or an absolute path (a leading ~ expands); required when the project has no forge
    tracker = "github",        # "local" (default), "beads" or "github" (GitHub Issues); this chooses where work items live
    claims = "beads",          # "local" (default) or "beads"; this chooses where the claim leases live
    forge = "github",          # "github", "forgejo" or "gitea" (the last two need a forgejo(url = ...) block and a writer), or leave the argument out for a project with no forge
    beads = beads(prefix = "proj"),  # the beads block: the id prefix of the beads database; required when tracker or claims is "beads", and refused otherwise
    base_branch = "main",
    gate = "make check",       # the same command that your CI runs
    # gate_steps = {"fmt": "make fmt", "lint": "make lint", "test": {"command": "make test", "report": "reports/*.xml"}},  # instead of `gate` and `test_report`: one named step for each command, in order, at most 96. The gate gives an exit code and an output for each name, and a merge needs a pass for every one. A step that sets `report` gets the report check of `test_report`, and the list needs at least one such step. The loader refuses `gate` and `gate_steps` together, and `test_report` next to `gate_steps`
    # A step that keeps private names out of a public repository: "name-scan": {"command": "sh scripts/name-scan.sh /home/jobs/private/names.txt", "timeout": "5m"}. The list is a file on the build host, outside every clone, with one name on each line. See docs/design/gate.md, "The name scan"
    # A step that refuses a head whose new test already passes on the merge base, for a pytest project: "new-tests": {"command": "NEW_TESTS_COMMAND='sh scripts/suite.sh' NEW_TESTS_REPORT='reports/junit.xml' NEW_TESTS_COMPLETE='test -s reports/junit.xml' NEW_TESTS_PATHS='test_*.py **/test_*.py' NEW_TESTS_EXEMPT='*.md docs/**' NEW_TESTS_CACHE=$HOME/.cache/new-tests sh scripts/gate-new-tests.sh", "timeout": "30m"}. A Go project sets NEW_TESTS_RUNS in place of NEW_TESTS_COMPLETE. The step runs after the step that runs the suite. See docs/design/gate.md, "The new-tests check"
    test_report = "reports/*.xml",  # required with `gate`; a glob for JUnit XML files, relative to the work tree. A local gate that exits 0 fails when no new file matches, a file does not parse, or the files hold 0 tests. A file that the gate leaves unchanged (same modification time and size) does not count. A gate on a build host fails when the glob matches no testcase element. The loader refuses a project without it
    # visibility = "private",  # optional; "public" or "private". A project that leaves it out counts as public. For a public repository, beehest refuses to copy files from this machine to a build host: the host clones the repository from the forge, and data moves only through a private bucket
    # pr_label = "made-by-beehest",  # optional; the label of every item pull request that the engine opens. The default is "made-by-beehest". An empty value is refused. The forge creates the label when the repository has none.
    # trusted_authors = {"your-login": 1234567},  # optional; the accounts whose issues, pull requests and comments count as yours, each login with its account number. In the repository of an organization no person is the owner, so list your own account there. `gh api users/your-login --jq .id` prints the number. A listed account can run code on this machine as you: list only an account that you trust as you trust yourself. See docs/design/trust.md, "The accounts that a project trusts"
    # max_spawn_depth = 3,  # optional; the deepest level below the run a user started at which spawn may start a run. The default is 3. Set 1 to let a run spawn but stop its children from spawning. A value below 1 is refused.
    # lane_start_gap_minutes = 30,  # optional; the least minutes between the starts of two lanes of a round, 1 to 1440. The default is no limit. vars.round.lane_cap limits how many lanes run at once.
    # notify = ["ntfy", "publish", "beehest"],  # optional; the program and its arguments. When a wait for the owner opens, beehest runs it once in a new empty folder and adds the item id and the question as two arguments. It also runs it when an item fails or stops and when a round ends, with one line of text in place of the question. There is no shell. A program that fails or hangs gets a log line and never fails the wait. The default is no notice.
    # notify_timeout = "30s",  # optional; how long the notify program may run, from "1s" to "10m". The default is "30s". A project that sets it must also set `notify`.
    # needs = {"programs": ["yq", "jq"], "setup": "export PATH=$HOME/go/bin:$PATH && "},  # optional; the programs that the gate calls. setup is the shell text that the gate puts before its command. beehest doctor and a run look for each program before the first agent step. The default is no check
    # security_alerts = False,  # optional; True makes a merge refuse a pull request with an open security alert at the gated head. The start refuses a forge that cannot read security alerts. The default is False.
    # pin_file =".tool-versions",  # optional; a relative path with no `..`. beehest reads the file at origin/<base_branch>, not in the work tree of the lane, one tool and its exact version on each line ("1.27.3", not "1.27"). Before a local gate runs, beehest asks each tool for its version by name, in the directory and the environment of the gate. A gate that sets its own PATH or runs the tool through a wrapper is not checked. A tool at another version, or one that gives no version, voids the gate: every step is unknown and the gate command does not run. A gate on a build host runs the same check on the host
    # gate_program = ["scripts/", ".golangci.yml"],  # optional; the repository paths that hold the program of the gate, with no `..` and no glob. A directory ends in `/`. An empty list changes nothing. The config adds the files that the gate tools (`make` and `golangci-lint`) read to a list that is not empty, such as `Makefile`, whatever the gate says. A path that the base branch lacks is legal and means the path must stay absent. A project with no `source` and no `forge` refuses it
    # sandbox = "on",  # optional; "on" or "off". "on" runs the shell of each agent step that sets no `sandbox` in the Claude Code sandbox: no network, and no read outside the work folder. A project that leaves it out gets "on". "off" runs those steps with no sandbox, for a project whose steps cannot run in it, such as one with an OpenCode step or one on Linux with no bwrap and socat. A step sets `sandbox = sandbox(network = [...])` to name the hosts that its shell reaches
    # sandbox_read = ["~/sdk"],         # optional; extra paths that a sandboxed shell can read. Absolute, or starting with ~/
    # sandbox_deny = ["~/.config/vault"],  # optional; extra credential paths, added to the built-in list
    # gate_network = ["proxy.golang.org"],  # optional; domains that the gate command can reach when the project has `sandbox = "on"` and the gate runs on this machine. The default is no network.
    # gate_allow_write = ["~/go/pkg"],      # optional; extra paths that the gate command can write. Relative paths start at the work folder.
    # gate_env = ["JAVA_HOME"],             # optional; the names of the variables of beehest that the gate command gets in the sandbox. It always gets PATH, HOME, the locale and the certificate variables. The first line of the gate output names each variable that it gets
    # sandbox_enforcer = "auto",            # optional; "auto" (the default) picks the best enforcer that can run here. "landlock" names one (Linux 6.7 or later).
    # vars holds the free settings of your workflow: any string keys, with None, bool, string, number, list and dict values. `facts().vars` returns them as written. The engine reads no key.
    # The remediation example reads these keys from it, and puts them into the prompt of each agent. A key that vars leaves out is empty.
    # vars = {
    #     "people": {"owner": "your-login", "third_party_idle_hours": "24"},  # a role to a login. The entry third_party_idle_hours is text, not a number: the idle hours after which a pull request of a third party counts as stale
    #     "epics": {"bugs": "proj-1"},                  # a queue name to its epic
    #     "gate_files": [".github/workflows/ci.yml"],   # the CI workflow files that the round derives its gate list from; the project then needs gate_steps. A job that can write or reads a secret, and a step that uses an action, are left out of the list and named in the output
    #     "gate_map": {"make test": ["test"], "go install x@v1": []},  # each derived CI command, exactly as the list prints it (the run text, then its shell, folder, env names, container, continue-on-error and if when set), to the gate_steps that run it, or [] when it is not a check; the round stops when a command has no key, a key is stale or a name is no gate step
    #     "conventions": ["AGENTS.md"],                 # the files to review against
    #     "brief_rules": ["Name the tempting wrong fix"],     # rules for the brief of an agent
    #     "stacked_rules": ["Merge the base pull request first"],  # rules for a pull request that stacks on another
    #     "limits": ["Never run rm on a glob"],         # hard limits, commands never run and real user data
    #     "traps": ["The build cache hides a stale tree"],    # measured traps and ownership rules
    #     "token_rules": ["Read a log by its summary lines"],  # token discipline, the dashboard, cross-repository steps and release steps
    #     "private_names": ["a customer"],              # names that no issue, comment, pull request, commit message or round branch may hold; each is text of 4 characters or more with no space at its ends. Keep a project file with names out of a public repository
    #     "changelog": "CHANGELOG.md",                  # the changelog file; the example workflow refuses a merge that leaves it untouched
    #     "mutation_command": ["sh", "scripts/mutation-pr.sh"],  # required by the example: the command of your mutation tool, a list of words. It runs on the build host in the slot class "mutation" (see the host block below), in a clone at the commit that the gate tested, with the base ref as its last word
    #     "review_skill": "your-review-skill",  # required by the example: the name of the skill that the sweep step loads after the implement step. The engine starts the sweep with this skill loaded
    # },
    # The remediation example reads the settings of a round from the key `round` of `vars`. The engine reads none of them, and the example refuses a missing or wrong one. A project has one `vars`, so put the key `round` in the same dict as your other keys:
    # vars = {"round": {
    #     "base": "integration/r2",         # the branch of the round; the round id is round/<base>; required
    #     "owner": "your-login",            # the login of the owner; required
    #     "lane_cap": 4,                    # the lanes that run at once, 1 or more; required
    #     "fix_rounds": 5,                  # the fix rounds for one item, 1 or more; required
    #     "label": "beehest-round",         # the tracker label that selects the items; set this or "items", not both; required
    #     # "items": ["12", "15"],          # the explicit list of item ids, in place of "label"
    #     "next_base": "integration/r3",    # the branch of the next round; empty means the round does not cut
    #     "merge": False,                   # True lets the round land approved items; the default is False
    #     "hand_off": False,                # True: the owner merges; the round marks the approved pull requests ready and waits, with merge True
    #     "integration_pr": 0,              # a number pins the integration pull request; 0 lets the round find it
    #     "requeue_minutes": 10,            # the minutes after which the round reads the queue again while children run, 0 to 1440; each timer pass runs the queue audit agent and the trunk sync; 0 turns the timer off; the default is 10
    #     "lane_kind": "impl",              # impl, papers or design; papers and design need "allow_paths"
    #     "steps": {"review": {"model": "your-model", "runner": "opencode-1", "family": "your-family"}},  # the model, the runner and the model family of a step; a step that sets a model or a runner names its family; a step left out keeps its default model, the pool pick and the family "claude"
    #     "review_family_waiver": "one vendor by contract",  # the reason that the review step may run on the family of the implement, fix or fix_late step; without it such a project is refused; two steps that name no family need none
    #     "design_after": 2,                # the fixes on one mechanism before the design step, 1 to 100
    #     "void_reruns": 2, "void_asks": 3, # the reruns and the owner questions for a void gate, or for a mutation run with no verdict, 0 to 100
    #     "escalate_after": 3,              # the last fix round on the step "fix"; later rounds start fresh on "fix_late", 0 to 100
    #     "handoff_percent": 80,            # the share of the context window at which the implement step, its sweep and each fix hand off to a fresh agent, 1 to 85
    #     # "streams": {"land": {"label": "land"}, "build": {"label": "build", "lane_cap": 5}},  # two or more streams on one base, in place of "label" and "items" and "merge"; each block sets "label" or "items" and may override lane_cap, fix_rounds, requeue_minutes, handoff_percent and steps
    #     # "merge_stream": "land",         # with "streams": the one stream that lands the approved items
    #     # With "streams", start each stream with `beehest round continue <base> --stream <name>`. The other streams hand each approved pull request to the merging stream by its label, which reviews and gates it again.
    # }},                                 # optional. Also: owner_email, acceptance, base_result, ledger_dir, base_reds, base_reds_file, issue_headings, hold_people, allow_paths
    build_host = "local",   # "local", or the name of a build host (a SkyPilot cluster, or the ssh alias of a machine or of the head node of a Slurm cluster; a letter, then letters, digits, dots and hyphens, with no trailing dot, no `..` and no `.-`), or a list of names such as ["gpu", "gpu-b"]
    # The first name of a list is the default. A run chooses another with the host argument of host_up. All the clusters share the host block below.
    # The host argument is required when build_host is a cluster name. For "local" it is optional and takes only the five keys below.
    # host = host(
    #     disk_floor_gb = 10,      # a job, a gate or an agent step starts here only with this much free disk; required in the block; the file system of TMPDIR or /tmp must have it too
    #     disk_wait_minutes = 10,  # a start under the floor waits this many minutes for space, then is refused (default 0: refused at once)
    #     max_run = "2h",          # the time limit of a host job and of the gate on this machine (default "1h")
    #     slots = {"mutation": 1}, # at most this many host jobs of a class at once, for a command call with slots = "<class>" (default: no class)
    #     gate_slots = 1,          # at most this many gates run here at once, over all projects (default 1)
    # ),
    # The block of a build host:
    # host = host(
    #     provider = "skypilot",   # the host adapter
    #     idle_minutes = 60,       # the host is deleted after this many idle minutes (default 60)
    #     stale_minutes = 20,      # a running job whose log does not grow for this many minutes is stopped (default 20)
    #     max_run = "24h",         # the host is deleted after this run time (default "24h"); SkyPilot documents this limit for GPU instances only
    #     disk_floor_gb = 50,      # a host with less free space gets no new job; required; the file system of TMPDIR or /tmp must have it too
    #     disk_wait_minutes = 10,  # a job under the floor waits this many minutes for space, then is refused (default 0: refused at once)
    #     slots = {"mutation": 1}, # at most this many host jobs of a class at once, for a command call with slots = "<class>" (default: no class); on an ssh host the count "all" gives a job of the class the host alone
    #     gate_slots = 1,          # at most this many gates build on the host at once, from 0 up (default 1); 0 keeps gates off the host; projects that share a host give the same value
    #     limits = {"small": {"gate_slots": 1, "slots": {"mutation": 0}}},  # with a list in build_host: the limits of a machine that is smaller than the others; takes gate_slots, slots, target_load, max_memory_pressure and slot_memory, and a count of 0 refuses the class on that host
    #     bank_budget = "20s",     # the bank scan gives each repository this long for all its git calls; a repository that is slower counts as unbanked (default "20s")
    #     lost_job_wait = "60m",   # how long a job that lost its link waits for the proof that it no longer runs; from "1m" to "24h" (default "60m")
    #     lost_after = "5m",       # how long a job gets no answer to a read before the wait ends as lost; above zero (default "5m")
    #     stop_limit = "5m",       # how long a job may take to end after a cancel; above zero (default "5m")
    #     max_memory_pressure = 20,  # ssh only; read, but not used at run time yet: a job will take no slot while the memory pressure is over this percent, from 0 to 100 (default 0: off)
    #     target_load = 1.5,       # ssh only; read, but not used at run time yet: a job will take no slot while the load average per core is over this, from 0 to 1000 (default 0: off)
    #     slot_memory = {"mutation": "4G"},  # ssh only; read, but not used at run time yet: soft memory limit of the unit of a job of a class of slots, "default" or "gate"; a whole number with K, M, G or T (default: no limit)
    #     private_remote = "git@example.com:your-org/your-repo-private.git",  # where beehest pushes unbanked work before the host goes down
    #     setup_command = "echo 'DPkg::Lock::Timeout \"300\";' | sudo tee /etc/apt/apt.conf.d/99-lock-wait >/dev/null && sh scripts/host-tools.sh system && PATH=/usr/local/go/bin:$HOME/go/bin:$PATH make setup",  # runs once in a clone of the project when the cluster is created, on the stock image, which has no make and only an old Go. This command sets up a beehest checkout, for a cluster that builds beehest: another project puts its own install steps here. The command makes apt wait up to 300 seconds for a lock that first-boot updates hold, installs make and the pinned Go with scripts/host-tools.sh, then runs make setup; skypilot only (default: no set-up)
    #     skypilot = skypilot(
    #         cloud = "gcp",       # empty leaves the choice to SkyPilot
    #         region = "us-central1",
    #         instance_type = "n2-standard-8",   # one size for every queue; or give instance_sizes, never both
    #         disk_size_gb = 100,  # boot disk size, 10 to 65536 (default: the size SkyPilot picks)
    #         spot = True,         # a spot instance; True or False (default False). A spot cluster has no max_run setting; the queue still ends each job at max_run
    #         # instance_sizes = "3:n2-standard-4,n2-standard-16",  # up to 3 waiting gates: the first type; more: the last type. The first gate starts the host
    #     ),
    # ),
    # A machine you own: provider = "ssh" takes the ssh block and refuses idle_minutes and the block of any other provider. beehest never deletes the machine: host_teardown banks the work and leaves it up.
    # A Slurm cluster you own: provider = "slurm" takes the slurm block, with the same keys as the ssh block. It names the head node (build_host is its ssh alias). Jobs run in the login folder, so slurm refuses work_root.
    # max_run goes to sbatch as --time. The cluster is yours, so no slot job holds it and host_teardown banks the work and leaves it up.
    # host = host(
    #     provider = "ssh",
    #     disk_floor_gb = 50,
    #     cleanup_command = "go clean -cache",  # optional, ssh only: beehest runs it on the host as the user of the host when the free space is under disk_floor_gb and no beehest job runs there. It can delete a cache that another running program uses. beehest itself deletes nothing (default: no command, and the host stays closed until you clean it)
    #     credentials = "none",         # optional, for a host that runs code you do not trust: it gets no SSH agent, key, X display, Kerberos credential or secret variable of yours. check config refuses it when ssh -G shows one, or a jump host. Only ssh and slurm accept it: skypilot refuses it, because sky launch can forward your agent and copies your cloud credentials to the cluster

    #     ssh = ssh(
    #         address = "10.0.0.5",         # the name or IP to connect to; the default is the ssh alias in build_host
    #         user = "ci",                  # the login user; the default is your ssh config
    #         port = 22,                    # 1 to 65535; the default is your ssh config
    #         identity = "~/.ssh/ci",       # a private key file, absolute or under ~/; the default is your ssh config and agent
    #         work_root = "/home/ci/work",  # where the repositories live; the default is the login folder
    #         known_hosts = "strict",       # "strict" (default) or "accept-new"; a host key that changes is always refused
    #         control_persist = "60s",      # idle time of the ssh connection that the calls share, in whole seconds; "0" opens one connection for each call
    #     ),
    # ),
    # The same for a Slurm cluster. The slurm block takes the keys of the ssh block, except work_root.
    # host = host(
    #     provider = "slurm",
    #     disk_floor_gb = 50,
    #     slurm = slurm(
    #         address = "head.example.org", # the name or IP of the head node; the default is the ssh alias in build_host
    #         user = "ci",
    #         known_hosts = "strict",
    #         cpus = 16,                    # optional: cores for each job, sbatch --cpus-per-task (1 to 4096); the default is the partition default
    #         memory = "64G",               # optional: memory for each job, sbatch --mem; a whole number with an optional unit K, M, G or T; a plain number is mebibytes
    #         scratch = "200G",             # optional: scratch disk on the node for each job, sbatch --tmp; the same format as memory
    #     ),
    # ),
)
