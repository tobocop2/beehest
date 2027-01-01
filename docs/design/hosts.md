# Build hosts

Part of the [beehest architecture](../architecture.md).

This part describes the build host contract, the three providers, the guards that protect work on a host, and the project keys that select a host.

## Build host

### The Host contract

`host` holds the `Host` contract: `Up`, `Status`, `Down`, `Submit`, `Wait`, `Cancel`, `WorkRoot`, `LostProof` and `Log`. An adapter is a child package.

Every provider also has `Drain` and `Resume`. They are not part of the contract, because no run calls them. The conformance suite asserts them on each adapter, and a host without them fails the suite. The disk-floor wrapper does not keep them.

The config names three providers, and each one runs:

| Provider | Machine | Creates and deletes it |
|---|---|---|
| `skypilot` | A cluster that SkyPilot makes | Yes |
| `ssh` | A machine of the owner | No |
| `slurm` | A Slurm cluster of the owner | No |

### The job key

A `Submit` with a key returns the job that the host already holds for that key, and starts no second job. A canceled job does not count: the next `Submit` of its key starts a new one. On `ssh` the new unit has the name of the old one, so the `Submit` first removes the cancel marker and the recorded end of the old unit. On `skypilot`, two submitters of one key at the same moment can each start a job. Each then cancels every job of that name except the one with the lowest number, so one job is left and both get its id. The engine builds the key from the run id, the step id and an id of the state folder. The key of a gate job also holds the head and the digest of the gate key, so a gate never takes the job of another commit or of another gate command. Two state folders give one item the same run id. The id of the state folder keeps their jobs apart. It is a hash of the machine name and the folder path, and a run records it at its start. An open run in a copy of a state folder keeps the id of the original, so do not resume it in both. A run that started before the id existed keeps its old key, so it finds its open job. A call outside a run has no key, and each such call starts a new job. Each try of a `command` call with retries is a step of its own, so each try has its own key and a retry of a failed job starts a new job.

A try that runs again after a crash has the key of its first run, and the tries before it are recorded steps that do not run again. A crash during try 2 therefore waits on the job of try 2, which the host still holds, and starts no job for try 1. One window is left: a crash after `Wait` returned and before the step recorded the result. The ssh provider has then released the unit, so that try starts again. A call with no retries has the same window.

### Shared packages and imports

- The ssh command line and the text of a failed command are in `host/link`.
- The wait states are in `host/jobwait`.
- No adapter copies them.

The adapters never import each other, and `depguard` denies every pair. `skypilot` runs its jobs on the job queue of SkyPilot, so it needs no other adapter.

The job id, job state, disk reading and host status types live in `model`, so layer 2 declares its own interfaces without importing `host`. Nothing outside a provider names SkyPilot or Slurm.

`host/hosttest` is the conformance suite, in the style of `forgetest`.

### The Slurm adapter

`host/slurm` is the Slurm adapter. It holds the job half of the contract (`Submit`, `Wait`, `Cancel`, `LostProof`, `Log`), the `Drain` and `Resume` of a provider, the job states and the parsers. It runs over a `proc.Runner` that reaches the head node, which is ssh. It works for any Slurm cluster that beehest can reach, and it creates and deletes no machine.

| Method | Runs over ssh |
|---|---|
| `Submit` | `sbatch` |
| `Wait` | `squeue`, then `sacct` after the controller forgets the job |
| `Cancel` | `scancel` |
| `Drain`, `Resume` | `scontrol` |

### The slurm provider

`slurm.Host` is the Slurm provider for a cluster that the owner provides. The `slurm` block names the head node, and `build_host` is its ssh alias.

| Method | Behavior |
|---|---|
| `Up` | Checks that the head node answers and that `sinfo` lists its nodes. It changes nothing. |
| `Status` | Absent when ssh cannot connect. Draining when Slurm drains a node. Otherwise up, with the free disk. |
| `Down` | Sends nothing: beehest did not create the cluster. |
| `Drain`, `Resume` | Run `scontrol update` on every node, which changes node state on a cluster that beehest does not own. They are not part of the `Host` contract. Only the conformance suite calls them; the run never does. |
| `Teardown` | Banks the work and leaves the cluster up. |

- No slot job holds the cluster, because nothing deletes an idle cluster.
- `host.max_run` goes to `sbatch` as `--time`. Slurm ends a job at the limit as `timed_out`.
- The keys `host.slurm.cpus`, `host.slurm.memory` and `host.slurm.scratch` go to `sbatch` as `--cpus-per-task`, `--mem` and `--tmp`, each as a separate argument. A key that is not set sends no flag, and Slurm uses the default of its partition. There is no key for free-form `sbatch` options.
- `cpus` is a whole number from 1 to 4096. `memory` and `scratch` are a whole number above zero with an optional unit `K`, `M`, `G` or `T`, such as `16G`. A plain number is mebibytes, as for `sbatch`. A key of the wrong kind (text for `cpus`, a number for `memory` or `scratch`) is refused when the project loads. A value of the right kind that `sbatch` cannot read, or that is out of range, is refused when the host is built, in `beehest check config` and in a run. The refusal names the key and its position.
- The `skypilot` provider does not read these keys: its Slurm queue sends `--time` only.
- Jobs run in the login folder of the head node, so the key `host.slurm.work_root` is refused for this provider.

### The ssh provider

`host/ssh` is the adapter for a machine that the owner provides and that runs systemd. It uses `host/link` for the ssh command line. It creates and deletes no machine: `Down` sends nothing, and `Teardown` banks the work and leaves the machine up.

`Up` refuses a machine:

- without a user manager,
- with a systemd older than 240,
- with linger off for the login user. The error tells the owner to run `loginctl enable-linger`.

`Submit` runs the command as a transient user unit (`systemd-run --user --remain-after-exit`, with `RuntimeMaxSec` from `host.max_run`). The user that `host.ssh.user` names runs the unit. On a cloud host that user is the job user that `scripts/host-setup.sh` makes (see below). The command text travels as base64, so the shell on the host cannot change it.

`Wait` and `Cancel` use the same engine as Slurm (`host/jobwait`). The poll reads the cancel marker, the unit properties and the size of the log in one ssh call.

| Unit state or `Result` | Read as |
|---|---|
| `deactivating`, `reloading` (systemd is stopping or reloading the unit) | Still runs |
| `exit-code`, `signal`, `core-dump`, `oom-kill`, `watchdog`, `resources`, `start-limit-hit`, `protocol`, `exec-condition` (every documented `Result` of a fault) | A failed job |
| `timeout` | The run limit |
| A value that beehest does not know | An error, never a guess |

Every process of the job is killed before the bank, also a process that left the process group of the unit. A kill that fails does not fail the wait. If the bank also fails, the kill error is part of the bank error. If the bank works, the wait logs a warning that names the job. Then the unit is stopped and reset after the bank. So the poll that first reads a final state writes it as an empty file beside the log. A second `Wait` for the same job reads that file, as a second read of a Slurm job reads `sacct`.

#### The hosts section of `beehest status`

`beehest status` lists each build host that a project declares, once, even when several projects declare it. The ssh provider is the only one with a reading. Each ssh host answers one read-only script in one call of ssh: the work root, the drain marker, the load averages, the core count, the memory pressure, the disk, the jobs that wait and what each one waits for, and the slots that jobs hold. A slurm or skypilot host shows the verdict `n/a`, because the scheduler of that provider owns the slots.

All hosts are read at the same time. A host that does not answer in 10 seconds shows the verdict `unreadable` and the reason, so N dead hosts cost one timeout. The text and the JSON print one value.

A host cannot say whether it drains when the marker is there and cannot be read, or is a link to nothing. It cannot say it when the state folder cannot be entered, or is no folder. `beehest status` then shows `unreadable` with the cause, and the host takes no new job.

The verdict is the first row that matches:

| Verdict | Rule |
|---|---|
| `unreadable` | The read did not answer, its output did not parse, the host is absent, beehest cannot build the host, or the host cannot say whether it drains. |
| `draining` | The drain marker exists. |
| `reserved` | A job has the whole host. See [A job that has the host alone](#a-job-that-has-the-host-alone). |
| `disk_low` | The free space is under `disk_floor_gb`. |
| `overloaded` | The load per core is over `target_load` (1.0 when the key is not set), or the memory pressure is over `max_memory_pressure`. |
| `underused` | Jobs wait for a slot and the load per core is at most 0.5. The slot caps hold the jobs back: raise `slots` or `gate_slots`. |
| `busy` | A slot is taken, or a job waits. |
| `idle` | No slot is taken and no job waits. |

Under the line of a host, the text shows who keeps jobs off it:

- `drained by ana@desk since 2026-12-27 09:10 UTC: "kernel update"`, for a drain. A marker with no text shows `drained, with no name on record`. A text that a person wrote by hand is the reason.
- `<unit> has the whole host`, for a job that runs alone.
- `<unit> waits for the whole host, so no other job starts`, while earlier jobs still run. This wait changes no verdict.
- `under the floor of 50G`, for a host under its disk floor. The rest of the line says what the cleanup command does: it runs, it waits until the jobs end, it ended with its exit status, or it was stopped. For a run that ended more than 10 minutes ago, the line gives the date and says that the command starts with the next job. For a run that is dated after the clock of the host, the line also says that the clock went back. While it runs, the verdict stays `disk_low` and not `reserved`. A project with no command shows `The project sets no cleanup_command`.

In the JSON, `drain` holds `by`, `since` and `reason`, and `whole_host` holds `job` and `waiting`. `waits` holds one object for each job that waits, with `job`, `run` (when the job has a job key) and `text`. `disk_low` holds `floor_gb`, `cleanup_command` (whether the project sets one) and, for the last run, `cleanup`, `recent` (whether it is so short ago that no other one starts now), `started`, `ended`, `exit` and `clock_went_back` (the run is dated after the clock of the host). When the temporary folder is under the floor, `temp_folder` holds the mount point of its file system and `temp_free_bytes` its free space, and the line names both. `no_inodes` and `temp_no_inodes` say that the file system of the work folder or of the temporary folder has no free inode, and the line says so. A field that does not apply is missing.

`host/sshtest` is the fake machine, and the adapter runs `host/hosttest` against it.

#### Make a build host

`scripts/host-setup.sh` makes a linux amd64 machine ready for the ssh provider, then proves it. It has two stages. The root stage runs once as root. The job stage runs as the job user, from a clone of the repository at the commit under test, and uses no `sudo`.

```sh
sudo sh scripts/host-setup.sh --stage root --watchdog idle-selfdestruct.service --job-key /path/to/controller.pub --work-root /home/beehest-jobs/work
sh scripts/host-setup.sh --stage job --work-root /home/beehest-jobs/work --watchdog idle-selfdestruct.service
```

The job user needs no manual step: with the work root in the root stage command, the two commands above are the whole setup. Set `host.ssh.user` to `beehest-jobs`. The adapter then logs in as the job user, and every gate step, agent run and `make setup` of a candidate commit runs as that user.

- **The rule.** Code of a pull request runs as a user that has no sudoers entry, is in no group that gives root, and can write no file that root or the admin user runs. The metadata guard refuses every user but root on the metadata server. So the token is out of reach by construction: the firewall stops every non-root user, and the user of the jobs can never become root. A guard on one process cannot give this. `NoNewPrivileges=` holds for one unit only, and the same user can start a new unit with `systemd-run --user` or log in again over ssh.
- **The job user.** The root stage makes `beehest-jobs` with `useradd --create-home`, with no extra group and no sudoers entry. The Google guest agent puts the users that it makes into `google-sudoers`. It does not touch a user that `useradd` made. The key of the controller goes in the `authorized_keys` file of the job user, and never in project or instance metadata. Root copies the key to `/etc/beehest/job-key.pub`, and the job user writes it into its own home with `sudo -u`. Root writes nothing in that home, so a link that the job user puts there does not lead root to another file. The stage refuses a key file that holds a private key or more than one line. It turns linger on for the job user, so that user has a user manager of its own. With the optional `--work-root`, it makes a missing work root for the job user with `mkdir -m 0755` and then `chown -h`, after it makes the job user. It makes only a folder that does not exist, and it never changes the owner or the mode of a folder that exists. `mkdir` fails on a name that exists, a link included, and `chown -h` follows no link, so a link that another user plants at the name between the check and the call takes nothing over. If the `chown` fails, the stage removes the folder that it made with `rmdir`, only when root still owns it, and stops, so the next run makes the folder again. `rmdir` removes an empty folder only and follows no link, so a folder with content, a link at the name, or a folder of another user stays, and the message says so. It refuses the same work roots as the job stage, and an existing work root that the job user does not own. For a missing work root it also refuses a parent folder, or a folder above it, that a user other than root and the admin can change. The parent folder itself may be sticky when root or the admin owns it, such as `/home/jobs`, because in a sticky folder no other user can rename or remove the new folder before `chown -h` runs. A sticky folder above the parent folder still counts, and so does a sticky parent folder that another user owns. These refusals, and the refusals of the work root text, the canonical path and a system folder, come before the first change to the host. Two checks wait until the job user exists: the owner of an existing work root, and a parent folder that another user owns. A work root in a folder that the job user owns, such as `/home/beehest-jobs/work`, is left to the job stage. A user unit of the job user, or an ssh login to itself, is still the job user.
- **Root stage refusals.** Before any change, it refuses a user that is not root, a machine that is not linux amd64, a folder that is not a clone of the repository, and a clone that a user other than root and the admin user (`SUDO_UID`) can write, or whose parent folders such a user can write. It judges `/usr/local/go` and `/usr/local/bin` and their parent folders the same way. Root runs the scripts of the clone, the Go in `/usr/local/go`, and `/usr/local/bin` comes first on its PATH, so a file there that the job user can write is a way to root. Write for the group counts unless the group is the primary group of the admin (`SUDO_GID`) and `getent` shows no other user in it: with a umask of 002 every clone of the admin is writable by that group. A sticky parent folder does not count. A folder whose owner `stat` cannot read counts as a folder of another user. If one of these paths is a link, the stage judges the target, the folders above the target, and the folders that hold the link, because a user who can write such a folder can replace the link. A link whose target does not exist yet is judged the same way. For a chain of links, where the target of a link is itself a link, the folder of each link in the chain is judged. A chain of more than 40 links, or a loop, is refused. Not held: ACLs are not judged, and links inside the clone are not judged. Only root or the admin can make a link inside the clone, and the root stage already runs the tracked files of the clone as root. A link in a middle part of the target of a link is also not judged: if `/usr/local/go` links to `/srv/a/go` and `/srv/a` is a link, the folder `/srv` is not checked. Only root or the admin can build that layout, and the admin already has sudo. It also refuses a job user that is in `root`, `sudo`, `admin`, `wheel`, `google-sudoers`, `docker`, `lxd`, `disk`, `shadow` or `staff`. On Debian, `staff` can write `/usr/local`, and the PATH of root starts with `/usr/local/sbin:/usr/local/bin`.
- **Job stage refusals.** Before any change and before any code of the clone runs, it refuses the root user, a user that can run `sudo` without a password, also for some commands only (`sudo -n -l` succeeds), a user in one of those groups, and a work root that the adapter refuses. It also refuses a work root that holds a single quote, a work root that is not its canonical path (a `.` or `..` part, a doubled or trailing slash, or a link), a system folder such as `/` or `/home`, and an existing work root that the job user does not own or cannot write. A missing work root needs a parent folder that exists and that the job user owns. The stage makes only that last folder, with `mkdir` and no `-p`, and it never changes the owner or the mode of a folder. If the parent belongs to another user, the root stage with `--work-root` makes the folder. The stage also sets `XDG_RUNTIME_DIR` to `/run/user/<uid>` and `DBUS_SESSION_BUS_ADDRESS` to `unix:path=<XDG_RUNTIME_DIR>/bus` when they are empty, because `sudo -u` and ssh start no session that sets them. A value that the caller sets stays. If `/run/user/<uid>` does not exist, the stage fails at once and tells the owner to run the root stage, which turns linger on. The work root belongs under the home of the job user, such as `/home/beehest-jobs/work`, and not under a folder of the admin user.
- **The watchdog.** The machine needs a self-delete watchdog unit. Each stage refuses to start, and refuses to finish, unless that unit is active, enabled and `Restart=always`. The host maker installs the watchdog. The script installs none. The watchdog runs as root, so it keeps the token and the compute scope that deleting the instance needs.
- **The metadata guard.** The root stage installs the unit `metadata-guard.service` and the rules file `/etc/beehest/metadata-guard.nft`. The unit loads an `nftables` table that rejects every TCP port but 53 to `169.254.169.254` and to `[fd20:ce::254]` from any user except root. That covers port 80, the HTTPS endpoint on port 443 and any later port. The IPv6 address is the one that Google Cloud documents for IPv6-only machines. DNS on port 53 is not touched. The unit runs after `nftables.service`, so the default `flush ruleset` of that service cannot drop the table. `PartOf=nftables.service` stops or restarts the unit when `nftables` stops or restarts. `PartOf=` does not carry a reload, and `systemctl reload nftables` also runs `flush ruleset`. So `ReloadPropagatedFrom=nftables.service` reloads the unit when `nftables` reloads, and its `ExecReload` loads the same file as its `ExecStart`. systemd runs that reload after the reload of `nftables`, because the unit is `After=nftables.service`. Between the two `nft` runs the table is absent for a moment. The unit runs before `network-pre.target` and before `systemd-user-sessions.service`, and `WantedBy=multi-user.target` loads it at every boot. The file makes the table, deletes it and defines it again, and `nft` applies the file as one change, so a restart leaves no moment without the rule. The unit has no `ExecStop` for the same reason. A second run writes a file only when it differs, and restarts the unit only when a file differs or the unit is not active.
- **Checks.** At the end of the root stage, a check fails the script unless the unit is active and enabled, the table is loaded, and root gets HTTP 200 for the token path. At the end of the job stage, a check runs in a user unit and fails the script unless the job user gets no answer on port 80 and port 443, over IPv4 and IPv6. A refused connection and a timeout are no answer. Any other `curl` failure fails the check, because it proves nothing. The job stage also checks again that `sudo -n -l` fails and that `id -nG` shows no group that gives root. The record holds `metadata user=refused sudo=none`.
- **Not held.** The guard holds for the code that runs as the job user. It does not hold for the skill scripts of a round that run as the login user of the admin, for a user who logs in as the admin, for the moment between the flush and the reload of the guard when root reloads `nftables`, for a start of `nftables.service` by root after boot when it did not run (a start runs `flush ruleset`, and the guard unit is already active), for `nft flush ruleset` typed by root, or for a host that uses OS Login: OS Login reads the metadata server as a non-root user, so the guard blocks it. The round hosts use ssh keys from the metadata and do not use OS Login. A service account without the compute scope would also keep the token away. It is not built, because the watchdog then cannot delete the instance.
- **Tools.** `scripts/host-tools.sh system` runs in the root stage. It installs the apt packages (among them `jq`, `socat` and `bubblewrap`, which the sandbox smoke needs), the Go toolchain that `go.mod` names (checked against the sha256 that go.dev lists) and uv. For a new Go, the old Go moves to `/usr/local/go.old`. The script deletes that folder only when the Go in `/usr/local/go` prints the pinned version. If both folders hold a Go and the one in place is not the pinned one, the script stops, names both folders and deletes neither. `scripts/host-tools.sh user` runs in the job stage and installs actionlint into the Go folder of the job user. A host maker with its own idle delete can run `system` alone. `make setup` and `make contract-tools-install` install the other tools at their pins.
- **The PATH of a job.** A job runs with the PATH of the user manager, not the login PATH. The job stage writes `~/.config/environment.d/zz-beehest.conf`, which puts the Go folders on that PATH and sets `BEEHEST_BD_132`. systemd reads the environment.d files in file name order and the last `PATH` line wins. The name `zz-` sorts after every file with a number prefix, such as the `99-environment.conf` that Ubuntu ships. The stage then reads `systemctl --user show-environment` and fails with the cause if the Go folders are not first. So a gate is plain `make check`.
- **The proof.** The job stage runs each tool once as a transient user unit, the way the adapter runs a job. A tool that does not run, or that is not at the pin in `go.mod`, the `Makefile` or `host-tools.sh`, fails the stage. A tool that `go install` builds shows no version in its own output, so the stage reads the `mod` line of `go version -m` and compares its version with the pin exactly. Then it runs the reads of `Up`: linger, the user manager, the systemd version and the work root.
- **The record.** The job stage writes `<work_root>/.beehest/host-setup.record` and prints it: the time, the commit, the kernel, systemd, the Landlock result, the watchdog state, the metadata check and the version of each tool. A kernel older than 6.7, or one without the Landlock module, is a warning only, because only an agent run on the host needs the sandbox.
- **A second run.** Each stage reads the user, the key, Go, uv, actionlint, linger, the environment file and the work root first, and changes them only when they differ. `apt-get` runs each time and changes no package that is installed. A second run of the job stage gives the same record except the time.

The last line of a pass of the root stage is `HOST-SETUP-ROOT-DONE`. The last line of a pass of the job stage is `HOST-SETUP-DONE`. No other path prints either.

### The SkyPilot provider

`host/skypilot` is the SkyPilot adapter. It runs the `sky` and `ssh` command lines through `proc.Runner`, links no cloud library and opens no listener. The `sky` command starts its own local API server; only a project that selects this provider gets it. A project with no `host` block builds no adapter and needs neither `sky` nor Slurm.

SkyPilot creates and deletes the cluster, and the job queue of SkyPilot runs the jobs: `sky exec -d` starts a job, `sky queue -o json` lists it, `sky cancel` stops it and `tail -c 16384` over `ssh` reads the end of its log file on the head node. The log path comes from the queue, so `Log` reads the same 16384 bytes as the other adapters.

- `Up` is the first call and `Down` the last.
- `Up` runs `sky launch --down` with `host.idle_minutes`. It passes `host.max_run` as the SkyPilot setting for the lifetime of an instance, which SkyPilot documents for GPU instances only.
- With `spot = True`, `Up` adds `--use-spot` and leaves out the `host.max_run` setting. SkyPilot refuses a spot instance in the instance group that the setting makes. The queue still limits each job to `host.max_run`, so the run limit still ends the job.
- With `disk_size_gb`, `Up` adds `--disk-size`. With `host.setup_command`, `Up` writes a task file and adds it to the launch line. SkyPilot runs the `setup` field of the file once, when it creates the cluster. The setup clones the project at the head of `base_branch` into `~/beehest-setup/<project>` and runs the command there. The command installs the tools. Each gate job still clones its own head. `Up` deletes the task file and its folder after the launch. SkyPilot runs the `setup` field again on each `sky launch` of a cluster that exists, and the clone fails when its folder exists. beehest starts only an absent host, so the setup runs once for each cluster. Keep it so: do not call `Up` on a host that runs. SkyPilot runs the setup inside `sky launch`, not through the ssh link of beehest.
- SkyPilot sets the idle delete before it runs the `setup` field, so a set-up command that fails leaves an idle host that SkyPilot deletes. It counts a host in set-up as busy, so the whole set-up, the clone included, runs under `host.max_run` (`timeout -k 30`, then `bash -i`). A set-up that hangs ends with exit 124, or with 137 when the script goes on after its child ends. The command runs in a new interactive `bash`, which reads `~/.bashrc` itself and takes what SkyPilot exports, so `source ~/.bashrc` and `conda activate` work. A process that the command starts in its own session, for example with `setsid`, outlives the limit and can keep the host busy.
- With a `setup_command`, the launch call of beehest has `host.max_run` on top of the 30 minutes of each other `sky` call, so a long set-up can end. A launch that hangs can then hold each gate that chooses a host or starts one for that time.
- A cloud does not keep the cluster name as written: SkyPilot writes it in lower case, with `-` for `.` and `_`, and cuts a long name. So `build-host` and `Build.Host` of one user are one machine. Before a start, beehest reads the clusters of every user. It refuses the start when another cluster has one name on a cloud with this one. The list has no refresh, so it can name a cluster that is gone: run `sky status -r` to clear it.
- "Listed" means the records of SkyPilot on the machine that runs beehest, not the cloud. If those records are lost, or the read fails, a machine that runs reads as absent. A read that fails starts the host and deletes nothing.
- A start that fails deletes the cluster with `sky down`, only when `sky status` listed no cluster of that name before the start. A short `ssh` fault at the `flock` check is a failed start too, so it deletes a good new host. A cluster that existed is never deleted, and neither is one that the status read could not rule out. A canceled run deletes it too. Starts on one machine of names that differ only in case, `.` and `_` run one at a time (a lock file below the user cache folder, in `beehest/host-starts`). Two machines, two users, or a `sky launch` by hand that start one cluster name at the same time are not held apart. Neither are two starts of long names that a cloud cuts to one name. So a failed start reads the clusters again before the delete. It deletes nothing when another cluster has one name on a cloud with this one, or when the read fails, and the error says that a host can be left. A canceled run, or a `sky launch` that runs longer than its limit, stops the `sky` client only: SkyPilot can go on with a cluster that it has not recorded yet. That host still gets the idle delete.
- One case stays open: the machine that runs beehest and the SkyPilot API server stops while the host is made, before SkyPilot sets the idle delete. Nothing deletes that host. If only beehest stops before the delete of a failed start ends, it can report nothing. After such a stop, look for it and delete it:

  ```sh
  sky status -r                 # the clusters that SkyPilot knows
  sky down <cluster>            # delete one of them
  gcloud compute instances list --filter="labels.ray-cluster-name~^<cluster>"   # Google Cloud, also when SkyPilot lost its record
  ```

  SkyPilot writes the label from the cluster name: lower case, `-` for each `.` and `_`, then a suffix for the user. It cuts a long name, so give `<cluster>` in that form and at most its first 20 characters. On another cloud, look in the console of the cloud.

#### What SkyPilot copies to a host

- By default SkyPilot copies the login files of each cloud that has them on the machine of the engine to each host, also for a cloud that is not enabled. For Google Cloud these are the logins that `gcloud` holds (`credentials.db`, `access_tokens.db`, `configurations`, `legacy_credentials`, `active_config`) and the application default login. Code on the host can read them.
- For a host that can be on Google Cloud (`cloud = "gcp"`, or no `cloud` key), `Up` passes `--config gcp.remote_identity=SERVICE_ACCOUNT`. The host gets the service account of SkyPilot and no Google login. A job there reaches Google storage only with the rights of that service account, which has none in another project. The value of beehest wins over a value in a SkyPilot config file of the user or of the project. With no `cloud` key, SkyPilot can put the host on another cloud, and that host gets the Google logins. Set `cloud = "gcp"` to stop that.
- That service account can manage each machine of the Google Cloud project. Use a Google Cloud project that holds only the build hosts.
- SkyPilot still copies the logins of each other cloud to a Google Cloud host, and on another cloud beehest changes nothing. To stop the copy for a cloud, set `<cloud>.remote_identity: NO_UPLOAD` in `~/.sky/config.yaml` (for example `aws` or `azure`). For a cloud that SkyPilot gives no such key, remove its login file from the machine of the engine. `allowed_clouds` does not stop the copy.
- A cluster that SkyPilot takes back deletes itself with the instance. beehest starts no watchdog: `--down -i` is the only self-delete.
- `Status` reads `sky status -r -o json <cluster>`, then the drain marker and `df` over `ssh`.
- SkyPilot prints its notes before the list, and beehest reads the list after them. An empty list can follow only a note on a cluster that does not exist, that SkyPilot deleted when idle, or that is gone from the cloud. A list after a note of a failed refresh is refused, because it holds the state from before.
- `Submit` runs one `sky exec -d` job. The job name holds the nonce of the job. The job id holds the launch hash of the cluster (`cluster_hash` of `sky status -r -o json`), the job number and the nonce. `Submit` reads the launch hash before the job and again after its number. If the two differ, the cluster was replaced and `Submit` returns an error.
- The job runs under `timeout -k 30` with `host.max_run`, rounded up to whole seconds. This ends the whole gate job at the run limit.
- `Wait` reads `sky queue -o json`, then the launch hash. A cluster that is gone, or that came back with another launch hash, ends the wait as lost, so the job number of a new cluster is never read for an old job. The answer `{}` of a cluster that is not up has no key for the cluster: it is a read with no answer, never a dead job.
- `Cancel` and the proof of a lost job run `sky cancel <cluster> <number> -y` and then read the queue.
- `Drain` writes a marker file in the login folder of the head node. SkyPilot has no node drain, so `Submit` reads the marker and refuses a draining host. If the folder of the marker cannot be entered, the read is an error.
- Every parser refuses an answer it does not recognise.

### Teardown

`host_teardown` of the three providers banks first. For `ssh` and `slurm`, its output `down` means banked and released, and the machine stays up.

### The invariant

A job runs for at most `host.max_run`, and `Wait` banks its work before it returns.

- The provider deletes an idle host with no beehest code alive.
- A provider that does not own its machine (`ssh`, `slurm`) has no idle delete. So `Down` is a no-op and `Teardown` is a bank.
- On `skypilot`, `Wait` banks the work of the host and returns a final state. No second job holds the cluster: the idle timer of SkyPilot counts the job of the gate.
- When the bank fails, `Wait` returns the state of the job together with the error.
- `Wait` and `Teardown` scan the same root: the login folder of the head node by its absolute path (`WorkRoot`).
- `Teardown` is the only way to stop a host with the guards. It scans, banks and stops the host. It takes no function, so a caller cannot pass a stub for the check.

#### The provider listing

The provider is the record of what exists, not the exit code of `Down` or `Up`. A provider that creates machines may add `Remaining`: what the provider still holds of this host, as instances and disks. Each remnant has a kind, a name and a state.

- After `Down`, `Teardown` reads the listing once, whatever `Down` returned. An empty listing is a nil error, also after a `Down` that failed. A remnant, or a listing that cannot be read, is `ErrNotDeleted`. The error names each remnant and keeps the error of `Down`.
- After `Up`, the start path reads the listing once (`AuditFailedUp`). A failed `Up` with a remnant, or with a listing that cannot be read, is `ErrLeftBehind`. A nil `Up` with an empty listing is `ErrNotCreated`.
- A provider with no `Remaining` is read through `Status`, as one instance. A provider that does not own its machine (`ssh`, `slurm`) is never read: it creates nothing.
- The listing covers this host only, not the whole account. The engine reads and reports. It never deletes what the listing finds.
- A canceled run reads nothing.
- The reason of `host_teardown` carries the remnants. There is no new output field.
- The SkyPilot listing is the cluster record of `sky status -r -o json <cluster>`, in any state. It lists no disk. The reason is in the next section.

#### The limit: a boot disk that outlives its cluster

No SkyPilot call lists the boot disk of a cluster that is gone, so the teardown audit cannot see one. After `sky down`, a boot disk that the cloud failed to delete is reported as a host that is gone (an empty listing). This is a documented limit of the audit, not a check that passes. It was measured in the SkyPilot source at SkyPilot 0.12.3.post1 and SkyPilot 0.14.3. The repository pins no SkyPilot version, and the facts below hold per version.

- `sky status -r -o json` is the cluster record. SkyPilot removes the record with the cluster.
- `sky volumes ls` reads the volumes in the state database of SkyPilot (`global_user_state.get_volumes`): the volumes that `sky volumes apply` or a task made, never a boot disk. It has no JSON output at 0.12.3.post1 and `-o json` at 0.14.3, and it lists volumes only at both. `sky storage ls` lists buckets.
- In the SkyPilot source that was read, the boot disk is launched so that the cloud deletes it with the instance. GCP: `autoDelete: true` in the boot disk entry of the launch template. Azure: `delete_option=DELETE` on the OS disk. AWS: the root device mapping names no `DeleteOnTermination`, so the EC2 default for a root volume applies, which is to delete it. OCI: `preserve_boot_volume=False`. Only these four clouds were read. `host.skypilot.cloud` is free text and SkyPilot ships more clouds; what they do with the boot disk is unmeasured. `sky launch` has no flag and the config schema has no key for this, so beehest sets nothing and cannot.
- So on those four clouds, a boot disk that outlives `sky down` is a failure of the cloud after the instance is gone. It is not a launch setting.

Beehest does not close the gap. It runs no `gcloud`, `aws` or `az` call, guesses no disk name, and never deletes: `Down` is called once. A per-cloud read would be a second client for each cloud and needs the owner to approve it. The test `TestRemaining_ListsNoBootDisk` pins that `Remaining` returns the cluster record only.

### The guards

The guards live in `host`, so every provider gets them. `Banked`, `Bank`, `FindRepos` and `EnsureUnused` take a command runner and run git or find through it, so the same code scans the machine of beehest or a remote host. `DiskFloor` and `WaitJob` take a `Host`.

#### 1. Banked

`Banked` lists every branch tip, tag, stash entry and worktree HEAD that is not an ancestor of a head or tag that `git ls-remote` reports on a remote with a host part.

- A path or `file://` remote does not count.
- A remote that cannot be read holds nothing.
- A repository with no remote is still scanned, and its commits are unbanked.
- An annotated tag counts by the commit it names.

Each repository gets one time budget, shared by all its git calls and all its pushes: `host.bank_budget`, a duration with the default "20s". The budget ends the local wait only: a git process on the host may go on after it. A repository whose git call fails, or whose budget ends, counts as unbanked, and the scan goes on to the next one. `Bank` refuses and never pushes from it.

`Bank` pushes the missing commits to `host.private_remote`, checks again, and refuses when anything is still missing.

- Each commit goes to its own branch, `beehest-banked/<12 characters of the commit>`, on the private remote.
- The push is a plain push that never overwrites a branch.
- All repositories of a host share that namespace.
- The branches stay until someone deletes them, and CI on the remote can see them.
- A retry after a partial failure pushes the same names.
- Uncommitted and untracked files are not banked: they are lost when the host goes.

#### 2. Repository scan

`FindRepos` has no depth cap. It lists a directory that holds `.git`, and a bare repository.

- A symlink as the root is followed.
- A symlink inside the root is not followed, so a repository reached only through one is not listed.
- A scan that fails, including one that cannot read a directory, refuses.
- A scan that finds no repository refuses.

A job with a folder of its own, such as a gate or a `command` with `at`, banks that folder only. At its end, a job with no folder reads the whole work root, except the folders of other jobs that run. A job holds a lock on its folder for as long as it lives, so the lock says whether the job runs, also for a job of another engine. The job that runs answers for its own work. The look reads the locks before it lists the repositories, and the list does not enter a folder whose lock is held at that read. A job holds the lock until its folder is gone. It deletes the clone first and the file that marks the folder after it, so the folder counts as the folder of a job for as long as a part of the clone is there.

- The lock of a killed job is free when its last process ends. Its work is reported from then on. A child that outlives the shell of the job holds the lock, so the work is reported when the child ends, or at the stop of the host.
- If the lock cannot be read, the work in the folder is reported.
- Any other clone below the work root with work that no remote holds ends the run, also when it has nothing to do with the run. Keep such clones out of the work root. The error names the path of each repository that it found.

At the end of a job, a refusal stands only when a new look refuses too. The engine looks at most three times. So a folder that goes away between two reads does not end the run. A repository that is still there and cannot be read ends it.

A look can name a commit that is gone at the next one, because the next job deletes the folder of a killed job. The delete stands, and the step is not refused for it. The engine writes a warning with the repository and the commit to the log of the run. It writes it only after the repository answered that it does not hold the commit, or its folder is gone. A repository that cannot be asked, for example over a dropped link, gets no warning. It writes none if a remote of the repository, or the private remote, gives the commit back. To ask a remote, the host fetches the commit into a new repository in a temporary folder, which it then deletes. If a remote does not answer within the time budget of the repository, the warning says that the remote could not be asked. A remote that gives no commit by its name gives no commit back. A remote that only the settings of the deleted clone reach is not reached. A canceled call, or a stop of the engine, between two looks writes no warning.

The stop of a host leaves nothing out: it reads the whole work root once, with the folders of the jobs that run. If a folder goes away during that look, the host stays up, and a new stop reads the work root again.

#### 3. Disk floor

`DiskFloor` refuses a new job when the free space is under `host.disk_floor_gb` or the reading is not readable.

When `host.disk_wait_minutes` is above zero, a job under the floor reads the disk again every 30 seconds for that many minutes. It starts when the space is back. A reading that cannot be read is still refused at once.

##### Free inodes

A file system can have free space and no free inode, and then no new file can be made there. The read of the disk runs `df -P -i` after `df -P -k` in the same call, and a file system with no free inode counts as under the floor. The refusal says to delete files, because a lower floor changes nothing. A file system that reports no inodes, as btrfs does, sets no limit. beehest reads the inode table of GNU and busybox `df`, so a host with another `df`, as on macOS, has no inode check. A `slurm` host has no inode check.

##### The temporary folder

A job writes its temporary files below `TMPDIR`, or `/tmp` when it is empty or unset. That folder can be on a file system of its own, and it meets the same floor.

- **One read.** The read of the disk of an `ssh` or `skypilot` host measures the work root (`skypilot`: the login folder) and the temporary folder in one call. When both are on one file system, nothing changes.
- **Which folder, on `ssh`.** A job is a unit of the user manager, so the read takes `TMPDIR` from `systemctl --user show-environment`, and `/tmp` when the manager has none. The value of the SSH shell does not count. On a host with no user manager the read takes the value of the shell. A value that names no folder refuses the host, and the error names `TMPDIR`.
- **Which folder, on `skypilot`.** The read takes `TMPDIR` of the SSH shell on the head node. A job starts through `sky exec`, and its environment is not measured.
- **Before a job.** No job starts while the temporary folder is under the floor. The refusal names its file system and the free space. Free space there, or lower `host.disk_floor_gb`. A memory-backed `/tmp` that is smaller than the floor closes the host.
- **After a job.** A job that fails while that file system is under the floor ends as stopped for the disk, so its gate is void.
- **This machine.** The same two rules apply to the starts below. A gate that fails or does not start for this reason is void.
- **Not covered.** A `slurm` job runs on a compute node that beehest does not read. A job that frees its temporary files before it ends is seen only by the watch of the disk.

##### The cleanup command

`host.cleanup_command` is a command of the project that frees disk space on an `ssh` host, for example `go clean -cache`. Without the key, a host under its floor stays closed until a person cleans it.

The command runs for each file system under the floor, the one of the temporary folder included, and for a file system with no free inode. It can free nothing on a temporary folder in memory that is smaller than the floor: it then runs again at each try, at most each 10 minutes. Lower the floor for such a host, or set `TMPDIR` of the user manager to a folder on a larger file system.

**beehest runs the command on the host as the user of the host (`host.ssh.user`, or the login user of your ssh config). It can delete everything that this user can delete, and it can delete a cache that a running job of another program uses.** beehest itself deletes nothing. It has no list of folders and gives no default command.

- **When it runs.** The host is under `disk_floor_gb`, and a job is about to start there or the placement of a gate skips the host. The placement starts the command and does not wait for it. A start that fails is a warning, and the next placement tries again. An unreadable disk starts nothing.
- **Alone.** The command holds the lock of the whole host, so it never runs beside a job of beehest, and a new job waits until it ends. If a job runs, the command does not start. The refused job then says so, and with `disk_wait_minutes` it tries again at each read of the disk.
- **Once.** The unit has the fixed name `beehest-cleanup`, so a second engine waits for the first command. After an end, no command starts for 10 minutes by the clock of the host, and the last result is the answer. A restart of the host ends this pause. A host that a person drained starts none.
- **Shared by projects.** The unit and the record are one for each user of a host. Two projects that name the same host and user get the result of the command that ran last, also when their commands differ. Give them one work root: with two, the status of one project shows a running command of the other as stopped.
- **Limits.** systemd stops the command after 10 minutes. A program that the command leaves behind with its output open keeps the host closed until then, so do not start a daemon in it. The end of an engine, a canceled run and a dropped link do not stop it.
- **After it.** beehest reads the disk again. If the host is still under its floor, the job is refused as before, and the refusal names the exit status. Exit 0 does not open the host.
- **Files.** `.beehest/cleanup.log` in the work root keeps the last 64 KB of the output. beehest never reads it, because the output can hold a secret. `beehest-cleanup` in the runtime folder of the user (`$XDG_RUNTIME_DIR`, or `/run/user/<uid>`) holds the start, the end and the exit status, and `beehest-cleanup.held` beside it says that a job held the host at the last try. That folder is in memory, so a full disk does not lose the record, and linger keeps the folder after a logout. A record that is there and that beehest cannot read, such as a link to nothing or a write that was cut, shows in `beehest status` as a record that cannot be read, and the next job starts the command. If the start cannot be written there, the command does not run, and the refusal says that no result is on record and names the runtime folder.
- **The gate key.** The key is a part of the host block, and the key of a gate holds the whole block. After the upgrade to the version that has it, the key of each gate changes once, so the first gate of each tree runs again.

A job that already runs is not covered: the watch of the disk below stops it as before, and no command runs for it.

The local machine meets the same floor. A project with a `host` block checks the disk of this machine before each of these starts: a new worktree, a new plain folder, an agent step, a command step that runs here, a gate that runs here (with or without the sandbox), the clone and the worktree of the owner gate, and the new worktree that a fork places. A refused gate step fails with exit code 1 and the refusal text; a refusal for the temporary folder alone gives a void gate. The check measures the worktree root and the state folder, and both must hold `host.disk_floor_gb`. A folder that does not exist yet is measured at its nearest parent that exists. The check waits for `host.disk_wait_minutes`, reads `df -P -k` and `df -P -i` every 30 seconds, and then refuses with the same error as a host. Each refusal names the folder. A project with no `host` block is not checked. A resume that finds its worktree reads no disk until its next step starts.

#### 4. In-use directories

`EnsureUnused` refuses when a process or one of its threads:

- has the directory as its working directory,
- runs an executable from it,
- holds a file open in it.

One call to `sh` on the host resolves the directory with `readlink -f` and matches the cleaned and the resolved path. Nothing resolves on the machine of beehest. A scan that fails counts as in use.

#### 5. Waits

`WaitJob` accepts only a final job state from the scheduler of the host. Any other state refuses.

A Slurm or ssh `Wait` can also end with one of these states:

| State | Condition | Then |
|---|---|---|
| `died` | The scheduler holds no record of the job for one minute. | |
| `stale` | The log did not grow for `host.stale_minutes` (default 20). | The wait sends one cancel and waits up to five minutes for its final state before it banks. If the job has not ended then, the error says the cancel did not take. |
| `lost` | No ssh read answered for five minutes. | The error is `ErrLost`. The job keeps running, and the error tells a person to cancel it before a new run. |

The disk guard of a host adds one more end. At each poll while a job runs, the wait of the job with the lowest place in the queue reads the free space with the same read as `DiskFloor`. When the host is under `host.disk_floor_gb`, that wait stops its job and ends as `disk_full`. A gate on a `disk_full` job has every step unknown, and the report says the host is the problem: it is not a failed gate. If the free space cannot be read, no job stops. The next poll reads it again. Only one job stops for each reading, and the next reading decides whether another job stops. A stop that fails is tried again at the next poll.

A job joins the list of the host when its wait starts, and leaves it when the wait returns, and its place leaves with it. A job that is submitted and not yet waited for is not in the list, so it never blocks another job and keeps no entry. The lowest place in the queue is the highest place number: the engine runs the lowest number first. The engine puts the number that it queued the call with in the context of the wait, and the guard reads it when the wait starts. A restarted beehest waits for the same jobs with the number that the engine restores from its store, so a restart does not make every job unplaced. A job whose place is not known, such as a run that was queued with no place, counts as the lowest place. When two jobs have the same place, the youngest stops first. "Youngest" is the job whose wait began last in this process of beehest: the adapters do not report the start time of a job. Two processes of beehest on one host each have their own list, so each stops its own job.

A dropped link never submits the job again.

#### Proof of a lost job

`LostProof` stops a job whose wait ended as `lost`, and then reads whether the job can no longer run. It never waits for the job, never banks, and is safe to call again.

- `Kind` is empty (no proof), `stopped`, `ended` or `gone`.
- `NoRecord` is true when the scheduler answered and holds no record of the job. It is no proof by itself, because the record can come late.
- No proof is not an error. A link that is down gives an empty `Kind`, a nil error, and a `Note` that says why.
- An error is a fault that no later call fixes, such as a job id that `Submit` did not return.
- The proof comes from the owner of the fact: `systemctl stop`, `scancel` with `sacct` and `squeue`. A list of machines in a cloud console is never a proof.

| Provider | Proof |
|---|---|
| `ssh` | `stopped`, when `systemctl --user stop` answers: exit 0, or exit 5 for a unit that is not loaded. The call writes the cancel marker first, and it makes the state folder if the machine has none. After the stop it resets the unit, so no failed unit stays. |
| `slurm` | `ended`, when `squeue` or `sacct` names a final state after `scancel`: `succeeded`, `failed`, `canceled` or `timed_out`. A state that is not final is no proof. An empty record (`died`) is no proof, because the accounting record can come late. The exit status of `scancel` is not read. Slurm can give a job number again after the controller lost its state. So the call first compares the name of the job with the key of the job, and it cancels no job with another name. A job with no key has no such name, and the call does not compare it. |
| `skypilot` | `gone`, when `sky status -r -o json <cluster>` answers an empty list. The call names the cluster, because an unnamed call lists only the clusters of the current user. When the cluster is up with the launch hash of the job, the proof comes from the queue after `sky cancel` (`ended`). A cluster that is up with another launch hash is `gone`, and nothing is canceled. A call that fails, an answer that is not recognized, an answer that lists other clusters and not this one, and a cluster that is not up are no proof, and the queue is not asked. The read does not cover a cluster in a workspace that the user cannot see, or a record that SkyPilot drops when it fails validation. |

The key `host.lost_job_wait` is the time that the engine waits for a proof. See the host block below.

#### The wait for a proof

When the wait of a project gate ends as `lost`, the gate keeps its host slot and waits for a proof. It submits no second job.

- The step `gate:lost-start` records the time that the wait starts.
- Each look is one step, `gate:lost-look.<k>` from 0. A look calls `LostProof` once, then reads the clock.
- A durable sleep of one minute comes between two looks, so a restart replays the earlier looks.
- Each look reads `host.lost_job_wait` from the config of the engine that runs it. A project with no host block waits for the default.
- A proof ends the wait as a void gate. `passed` is false, every step of the list is `unknown`, and the report says "the gate job was lost on <host> and the proof is <kind>". The field `host_loss` holds the job, the host, the head, the proof and the time of the look. The item run records the loss as the step `<call>/host-loss`, and the field `host_losses` counts the losses of the item tree. See "The host loss fields" in [workflow-files.md](workflow-files.md).
- A look with no proof at or after the limit ends the wait, and the host slot and the exclusive slot are free. See "The owner wait for a lost job" below.
- A look whose read of the proof fails fails the gate with that error.
- If the run is canceled during the wait, the engine calls `LostProof` once more under a context that the cancel does not reach. A call with no proof is logged, because the job can still run. The wait never cancels the job: a cancel waits for the job and banks its work.
- A build with no host reader has no proof, and the wait runs to the limit.

#### The owner wait for a lost job

When the wait for a proof reaches the limit, the item run asks the owner. Only the item run receives an answer, so this wait is never in a child run.

- The run reads `running`, and no step fails. A parent that gathers the run keeps it.
- `beehest status <run id> --json` shows `lost_job` with `job`, `host`, `since` and `limit`. The question names the job, the host and the cancel command of the provider.
- After each answer, the step `<call>/lost-ask.<n>` from 0 calls `LostProof` once. The documented answer is `CONTINUE`, and any answer reads the proof.
- A proof gives the void gate of the wait above, and clears `lost_job`.
- No proof asks the owner again.
- The owner wait starts no gate job. No rerun of the head comes before a proof.
- A read of the proof that fails fails the gate with that error.

### Host config

A project selects a host with `build_host` and the `host` block.

#### The host block

- The `host` block is required when `build_host` is a cluster name, and optional when it is `"local"` (see [The host block of this machine](#the-host-block-of-this-machine)).
- `host` is one block that every cluster of `build_host` shares, or a dict from a cluster name to its own block, such as `host = {"box": host(...)}`. Each key of the dict must be a cluster that `build_host` lists, and each listed cluster other than `"local"` must have a key.
- `provider` is `skypilot`, `ssh` or `slurm`.
- Each provider declares its own block, and the config reads no key of it. The `skypilot` provider takes the `skypilot` block, `ssh` takes the `ssh` block, and `slurm` takes the `slurm` block.
- A block of another provider is refused, and the refusal names the block and the provider.
- `idle_minutes` is refused for `ssh` and `slurm`, because beehest does not delete a machine it does not own.
- `cleanup_command` is a command that frees disk space when the host is under `disk_floor_gb`. Only `ssh` takes it, and it is refused when it is empty. See [The cleanup command](#the-cleanup-command).
- `setup_command` is a command that runs once, in a clone of the project, when beehest creates the machine. It has `host.max_run` to end. It is refused when it is empty, and refused for `ssh` and `slurm`, because beehest does not create a machine it does not own. It runs on the stock image of the cloud, which has no `make` and only the old Go of apt (1.18), so the command installs what it needs first. The example in `examples/config/projects/example.star` sets up a beehest checkout, and another project puts its own install steps in the command. The example sets `DPkg::Lock::Timeout`, so that apt waits for a lock that first-boot updates hold, runs `sh scripts/host-tools.sh system` to install `make` and the Go that `go.mod` names with its go.dev checksum, and then runs `make setup` with `/usr/local/go/bin` and `$HOME/go/bin` on the `PATH`. The default is no set-up, and then no task file is written.
- An unknown key or block is refused.
- `lost_job_wait` is a duration with the default `"60m"`, from `"1m"` to `"24h"`. It is the time that the engine waits for a proof that a lost job no longer runs. It is allowed for all three providers. A value outside the range, or text that is not a duration, is refused, and the refusal names the key and the range.
- `lost_after` is a duration above zero with the default `"5m"`. It is the time without an answered read of a job before the wait for the job ends as lost. It is not `lost_job_wait`: that key is the time the engine waits for a proof after the loss. It is allowed for all three providers.
- `stop_limit` is a duration above zero with the default `"5m"`. It is the time that a job may take to end after a cancel. When the job is not final by then, the cancel ends with an error. It is allowed for all three providers.
- A value of `lost_after` or `stop_limit` that is zero, negative or not a duration is refused, and the refusal names the key.
- `slots` is an optional dict from a slot class name to a count, such as `{"mutation": 1, "bench": 2}`. On an `ssh` host the count can be `"all"`: a job of the class has the host alone. See [Slot classes](#slot-classes). The class name `gate` is refused: use `gate_slots`.
- `gate_slots` is the number of gates that the host builds at once. It is a whole number from 0 to 1048576, with the default 1. A host with 0 takes no gate. A project whose every host has 0 is refused. A value outside the range, or one that is not a whole number, is refused, and the refusal names the key. Two projects that declare one host must give the same value.
- `max_memory_pressure` is a whole number from 0 to 100. It is the highest memory pressure, in percent, at which a job takes a slot. The default is 0, which turns the check off. Only the `ssh` provider takes it.
- `target_load` is a number from 0 to 1000. It is the highest load average per core at which a job takes a slot. The default is 0, which turns the check off. Only the `ssh` provider takes it.
- `slot_memory` is a dict from a slot class to a size, such as `{"mutation": "4G", "default": "2G"}`. The size is a whole number above zero with an optional unit `K`, `M`, `G` or `T`, as `systemd` reads it, with no percent. The unit of a job of that class gets a soft memory limit of that size. A class is a key of `slots`, `default` (a job with no slot) or `gate`. A class with no entry has no limit. The default is no limit. Only the `ssh` provider takes it.
- `limits` gives a host of the list its own limits. It is a dict from a name in `build_host` to a dict of the keys that differ: `gate_slots`, `slots`, `target_load`, `max_memory_pressure` and `slot_memory`. Use it when one machine of the list is smaller than the others, such as `limits = {"small": {"gate_slots": 1, "slots": {"mutation": 0}}}`. A key replaces the whole value of the shared block, so `slots` of a host names every class of that host. The gates are still placed among all hosts of the list. It is refused beside one host, for a name that `build_host` does not list, for a key that is no limit, and in a block of a `host` dict or of `"local"`.
- The loader reads and checks the three keys `max_memory_pressure`, `target_load` and `slot_memory`. On an `ssh` host with at least one key set to a value above zero, the unit of each job gets `-p CPUWeight=100`, so every job has the same cpu share whatever its count of processes. When `slot_memory` has the class of the job (a job with no slot is of the class `default`), the unit also gets `-p MemoryHigh=` with the size as written. `MemoryHigh` slows a job that goes over it and never kills it. `Up` refuses such a host when the user manager of the login user has no `cpu` or `memory` controller, and, for `max_memory_pressure`, when the host has no `/proc/pressure/memory`. The refusal names the keys that are set. A job that takes a slot also waits while `max_memory_pressure` or `target_load` is over its limit. The job script reads the `some avg10` line of `/proc/pressure/memory` and the first field of `/proc/loadavg` divided by `nproc --all`. It takes no slot until each figure is at or under its limit. A figure that the job cannot read, such as an empty file, counts as over the limit. The job waits in the retry loop of a full slot class and shows the same marker. While it waits it holds no slot lock, and it holds the admit lock only for the length of each check. One job at a time reads the figures. After a job starts, no other job starts for 10 seconds, so the lagging pressure figure shows the new job before the next one reads it. A job with no slot does not wait on the figures. A host with none of the three keys behaves as before. A value outside its range, or of another type, is refused, and the refusal names the key, for example `host.target_load`. A `slurm` or `skypilot` host refuses each of the keys, and the refusal names the key and the providers that take it.
- `beehest check workflow --project` prints a note that lists the keys that the host sets, and `beehest check workflow --dry-run` prints them before the first step. A host with no key gets neither.
- `credentials` is optional, and its only value is `"none"`. It is the statement of the owner that the host gets no credential of the owner: no SSH agent, no key, no X display, no Kerberos credential and no secret variable. Declare it for a host that runs code you do not trust. Any other value is refused, and the refusal names `"none"`. The `ssh` and `slurm` providers accept it. The `skypilot` provider refuses it at load, for `check config`, `run`, `join` and `serve`. The `sky launch` command reads the ssh config of the owner by the address of the cluster, so it can forward the agent of the owner, and it copies the cloud credentials of the owner to every cluster (see "What SkyPilot copies to a host": a Google Cloud host gets no Google login, but it gets the logins of the other clouds). beehest cannot stop either, so it cannot keep the promise for SkyPilot.
- For a host declared `credentials = "none"`, `beehest check config` runs `ssh -G` for each cluster that `build_host` names, with the ssh options of the link of that host, and connects to nothing. It refuses the host unless `forwardagent` is `no`: a socket path or `$SSH_AUTH_SOCK` forwards the agent too. It refuses the host unless `forwardx11` is `no`, and when `gssapidelegatecredentials` is `yes`, which gives the host the Kerberos credentials of the owner. It also refuses a `sendenv` other than `LANG` and `LC_*`, and a `setenv` whose name marks a secret, by the rule of the `env` builtin. It refuses a host that ssh reaches through another host, with `ProxyJump` or `ProxyCommand`: beehest cannot check what ssh gives that other host, such as the agent. To use a jump host, remove `credentials = "none"` for that host. The refusal names the host and the setting, and never shows the value of a variable. `Up` runs the same check before its first call to the host. This check covers the `ssh` and `slurm` providers.
- Every ssh call to a host declared `credentials = "none"` also passes `ForwardAgent=no`, `ClearAllForwardings=yes`, `ForwardX11=no`, `ForwardX11Trusted=no`, `ControlMaster=no`, `ControlPath=none` and `GSSAPIDelegateCredentials=no`. `ControlMaster=no` and `ControlPath=none` make each call its own connection: a call that joins a connection opened earlier, for example by `ssh -A`, keeps the agent of that connection whatever its own options say. The check runs `ssh -G` without these options, so it tests the ssh config of the owner. A host without the key runs no `ssh -G`, and its calls are unchanged.

#### The host block of this machine

A project with `build_host = "local"`, or with `"local"` in its list, can hold a `host` block for this machine. The block takes five keys, and each other key is refused by its name, `provider` and `credentials` included.

| Key | Effect on this machine |
|---|---|
| `disk_floor_gb` | The floor of free disk. Required in the block. |
| `disk_wait_minutes` | The wait for space before a start is refused. |
| `max_run` | The time limit of a host job and of the gate here. The default is `"1h"`, also with no block. |
| `slots` | The slot classes and their counts. |
| `gate_slots` | The gates that run here at once, over all projects of the engine. With no block, a gate here takes no slot. |

`target_load`, `max_memory_pressure` and `slot_memory` are refused because the script of a remote job applies them, and it needs `flock` and `/proc`.

#### A host job on this machine

A `command` step or a program `gate` with a `host` runs as a program on this machine when the build host of the run is `"local"`. It is one recorded step, with no submit and no wait.

- The job holds a slot of its class under the key `host:local`. With no block, the class `default` has one slot and any other class is refused. A command with `retries` takes no slot.
- The job runs in the worktree of the item. When the sandbox of the project is on, the job runs in it, with the read, write and network lists of the gate. A sandbox that cannot start is an error, and the program does not run outside it.
- On Linux, a gate in that sandbox cannot listen on a port and cannot start `bwrap` (see [The plan](sandbox.md#the-plan)). If the tests of the project need one of these, run the gate on a build host that has `credentials = "none"`. That does not work for a private repository, because such a host holds no forge credential to clone it with.
- The job gets a small environment: the path, home, locale, proxy and certificate variables of the engine, and no `SSH_AUTH_SOCK`. This holds for a gate too, with the sandbox on or off. No other variable of the engine reaches it.
- A job that reaches `max_run` is an error, as on a remote host. A shorter `timeout` of the call wins.
- The process group of the job is a row in `agents.pgid` (see the [durable loop](durable-loop.md)). On Linux, with `agents.reap_leftovers` true, the job also runs in a systemd user scope, in the sandbox or outside it, and the row names it. After a crash, the next start kills the group and stops the scope before a run resumes, and then the job runs again.
- A gate that waits for a slot of another host is refused when the project changes to `"local"` before the gate starts. Start a new run of the item.

Three gaps remain:

- A crash between the start of the process and the write of its row leaves a process that no start finds.
- A gate step that has a `timeout` leads a process group of its own. A cancel, the time limit of the gate and a stop of the engine end that group too. After a crash, the step runs until the next start ends it. If the engine is killed while it ends a job, or if only the shell of the job is killed, and no scope holds the step, the step runs until its own `timeout`.
- A child can leave the process group of the job, with `setsid` or in a group that a shell made with `set -m`. When no scope holds it, it lives on if the kill does not find it. The kill finds it while the leader of its group is a child of a process in the process group of the job. So it lives on after a normal end of the job. After a time limit, a cancel or a crash, it lives on if the kill finds no such leader, for example when the parent of the leader ended first, or when the process is two groups below the job. This is the case on macOS. On Linux it is the case with `agents.reap_leftovers` false, and on a machine with no systemd user manager.

#### Drain a build host

A drain keeps new jobs off a host while its running jobs end. A person sets it and a person ends it. No run and no engine does.

```sh
beehest host drain box --reason "kernel update"
beehest host resume box
```

- The drain is the file `<work root>/.beehest/drain`. It holds one line: the time in UTC, the person and machine, and the reason. The reason is one line of at most 200 bytes.
- The first drain stays. A second `drain` changes nothing, says who drained the host, and exits with 0.
- Each person who can log in to the host can end the drain of another. `resume` says whose drain it ended. On a host that is not drained, it says so and exits with 0.
- If the marker cannot be read, the commands still drain or resume the host. They say that the note cannot be read, and exit with 0.
- The commands read the config and call the host. They open no database and need no engine.
- If projects use the host with more than one work root, the command changes each one. A work root that fails is named, the others still change, and the command exits with 1.
- A running job ends as usual. A job that waits on the host for a slot does not start until the drain ends. That wait counts against `host.max_run`.
- A new job is refused with the name of the person and the two commands to run: `beehest host resume <host>`, then `beehest resume <item>`. A replay of a step finds the job that it started, also on a drained host.
- Only the provider `ssh` is accepted. A drain that `beehest status` cannot show would close a host with no word. Drain a Slurm node with the tools of Slurm.

#### A job that has the host alone

A slot class with the count `"all"` gives each of its jobs the whole host, such as `slots = {"bench": "all"}`. Nothing runs beside such a job: no gate, no job of another class, no job with no slot, and no job of another engine or project with the same work root.

- Two lock files in `slots/` hold the rule. Every job shares `.host.lock` from its start until the last process that holds the lock ends. A whole-host job holds that lock alone.
- A whole-host job first takes `.turn.lock` and keeps it until it ends. A job that comes later waits for the turn, so a stream of small jobs cannot pass the whole-host job. When it ends, all the jobs that wait have the same chance. There is no strict order.
- The kernel frees both locks when the last process that holds them ends. So a killed job or a restart of the host opens the host.
- Each child of the job inherits the locks. A child that outlives the job keeps the host closed, and `host.max_run` does not end that child. The engine ends it when it stops the unit of the job, after it has the result. If no engine runs, stop the unit that `beehest status` names.
- A process that closes the inherited files, or that runs in a unit of its own, does not hold the host. Start no such process in a job.
- Do not remove a lock file while a job runs. If both files are gone, a later job starts beside a whole-host job, and the status does not show it. If only `.host.lock` is gone, the status says that the whole-host job waits although it runs.
- A reservation is a lock and not the drain marker, so the end of a job never ends the drain of a person.
- The class runs one job at a time. The wait counts against `host.max_run`, as the wait for a slot does.
- The record of a queued job keeps its count and the whole host. A change of the host block changes only later jobs.
- A gate never takes the whole host.
- Only the provider `ssh` takes `"all"`. On `"local"` beehest cannot hold back the agents, and Slurm and SkyPilot place jobs themselves.
- Each job of an `ssh` host needs `flock`, also a job with no slot. `Up` refuses a host that has none.
- Two projects that name one host with two work roots do not share the locks. Give them one work root.

#### Slot classes

A slot class limits the host jobs of one kind. The engine runs at most the stated count of jobs of one class on one host at once. It knows a class by its name only. The limit holds for one host. The engine queue limits the jobs of one database: the `dbos.db` of one state folder, or the Postgres database that `BEEHEST_DATABASE_URL` names. One engine owns each database, because a second engine on a Postgres database is refused. The job script on the host limits the jobs of every engine, so two engines with separate databases share the count on the host.

- The job script takes one of `count` lock files with `flock` before the command runs. The files are `slots/<class>/<i>.lock` in the work folder of the host. The kernel frees a lock when the last process that holds it ends, so no cleanup and no lease table exist.
- A held lock makes a job wait: `flock` reports it with exit 1. A `flock` that cannot run, or that ends with another status, ends the job with that status and a message.
- A job that waits for a lock writes a marker file. The poll reads the marker and reports the job as `pending`, so a waiting job is not stale. The wait counts against `host.max_run`. A stop signal while the job waits removes the marker. A kill that no shell can catch leaves it, and no poll reads it for a job that is not running.
- The marker holds the job key of the call, then what the job waits for: a slot of a class, the job that takes the whole host, the running jobs or the end of a drain. The job writes it again at each try. On an `ssh` host, the read of the load leaves out a marker that is older than 5 minutes.
- Before a job starts on a build host, the engine stops each canceled gate job of that host again when it does not know that the job ended. A cancel can miss its job: the host did not answer, or no engine ran. The engine asks again until `jobStopLimit` (5 minutes) after the cancel. Then a job that the host holds no record of counts as ended. Any other job with no proof of its end refuses the new job, and the error names it. The engine reads the run of the canceled job again before each stop. A run that was resumed or released in the meantime keeps its job. If the release comes at the moment of the stop, the gate finds its job canceled and submits a new one. The attribute `job_stopped` on the run of the canceled job holds the answer. The engine looks only at the jobs of its own build, so after an upgrade it does not find a job that the earlier build left.
- On `ssh`, `slurm` and `skypilot`, a job behind a canceled job waits, and starts by itself when the place is free. `host.max_run` ends a job that still waits. A canceled job keeps its place while a program of it still runs.
- On an `ssh` host, the text of a waiting job names each job that holds the lock of a place. For a canceled one it says so and gives `systemctl --user stop <unit>`, which you run on the host. It also covers a whole-host job that waits behind a canceled job with no slot. A `slurm` or `skypilot` host shows no name.
- If the command has run and the place stays held, a program of the job still runs. Find it on the host and end it. The command does nothing for a program that systemd no longer holds in the unit, and a program that no signal ends needs a restart of the host.
- On an `ssh` host with `target_load` or `max_memory_pressure` set, a job can wait while a slot of its class is free. The text then says that the slot is free and names no job.
- On an `ssh` host, `beehest status` shows the text in the lines of the host, with the run that submitted the job. The engine log gets one line when the wait starts and one when the job that has the place changes. The engine reads the holders at the start of the wait and then once in each `host.stop_limit`, so the log can be that late.
- On an `ssh` host, if `host.max_run` ends a job while it waits, the report of the gate and the error of a command also say what the job waited for and who had the place.
- Every engine that uses a host gives the same count for one class. Equal counts are needed. With different counts the lower count does not hold, because each job takes any free lock of its own count.
- `Up` refuses a host with no `flock` command on `ssh`, `slurm` and `skypilot`, and the refusal says to install `flock`.
- The `ssh` host decides that a slot is held with a `flock -n` probe of its file. The probe takes the lock for a moment when the slot is free, and gives it back at once. A slot reads as free from the first read after its last holder ends. While a probe or a job holds the file, a free slot reads as held for the length of one probe. This error is on the safe side: the engine waits one poll and never starts an extra job. A job that races a probe fails its own `flock -n`, takes the next file, or waits and tries again.
- The read does not use `/proc/locks` to decide that a slot is held, because the kernel drops or repeats a line of that file while other locks change. The read uses `/proc/locks` only to name the holder of a held slot. When the holder that the file names is the `flock` program, which ended, the read names a job of beehest that holds the lock through that file. The key of a slot file is the device of its mount, from `findmnt`, and its inode, from `stat`. A process of the table is not the holder when its descriptors can be read and none of them opens the slot file. So a program that got the process number of an ended holder is not named, also when its descriptors cannot be read, as for a process of another user, if it started after the last take of the slot: the job that takes a slot writes the uptime of the host into its lock file, and the read compares it with the start time in `/proc/<pid>/stat`. Both count from the boot, so a step of the host clock changes neither. A lock file with no uptime, as a job of an older build or a failed write leaves it, names a running process only when a descriptor of it on the slot file has the lock. A held slot with no named holder has pid 0 and no unit. This includes a failure of `/proc/locks`, `findmnt` or `stat`.
- A slot file that the probe cannot open stops the read with an error that names `flock`. The read never reports a slot as free when it cannot decide.
- The probe asks the kernel about the file, so the read is valid in a child process namespace: held slots read as held, with pid 0. An ssh login in another mount namespace than the jobs reads other files and is not supported.
- On `slurm` the lock files are in the login folder. A cluster with many nodes and no shared file system that supports `flock` runs the jobs of different nodes with no limit.

- A class name holds letters, digits, dot, underscore and hyphen, and starts with a letter or a digit.
- A count is a whole number from 0 to 1048576, or `"all"` on an `ssh` host. Any other value is refused, and the refusal names the class.
- The host refuses a class with the count 0: a `command` call that names the class on that host ends with an error that names the host. With `default` at 0, the host refuses each call that names no class. A call with `retries` asks before each try, and a refusal ends the call with no other try. `beehest status` shows such a class as `off`.
- A `command` call joins a class with `slots = "<class>"`. See `command` in the workflow file reference.
- The jobs of a class with one count share one durable queue, named `slots:<class>:<count>`, with one partition for each host. A job of another class never waits for it. Two hosts with different counts for one class use two queues, so each host keeps its own count.
- The engine records the count in the input of the job when it queues the job. A rewind of the job reads the queue from that input.
- A change of a count in the `host` block takes effect for the next job that queues. A job that is already queued stays on the queue with its old name and still runs, because the queues live in the database. For a short time a host can run the old count plus the new count at once.
- A job that was queued by a build before the count was recorded has no count in its input. A resume cannot put it back in a queue, and it fails with an error that names the run, the step and the job. Run the item again from its start. Before an upgrade, let the slot queues drain.
- A call names a class that the `host` block of its project lists. Any other class is refused when the workflow calls it, and the refusal names the class and the host.
- Projects share a host by name. If two projects declare the same host and give different counts for one class, the config load is refused, and the refusal names the host, the class, both projects and both counts. Equal counts are fine.
- A `command` call with a `host` and no `slots` runs in the class `default`. Its count is the entry `default` in `slots`, and 1 when the block names none. Two projects that declare one host must give the same count for `default`. The `beehest` program always has the slots resolver, so a project with no `slots` entry runs its host jobs one at a time on each host. A call with `retries` takes no slot: a slot job waits on its queue once, before the step of the call, and the tries of a retried call are steps of their own.
- A gate uses the reserved class `gate` with the count `gate_slots`, on the queue `slots:gate:<count>`.
- A gate that was queued before an upgrade waits on the old queue `hosts`. That queue is gone. Let the gates drain before an upgrade, or run the item again from its start.

`cmd/beehest/adapters.go` picks the provider from its host block by `provider`, like the tracker and the forge. `beehest check config` builds the host of each project.

| Block | Keys |
|---|---|
| `skypilot` | `cloud`, `region` (needs `cloud`), `instance_type`, `instance_sizes`, `disk_size_gb` (a whole number from 10 to 65536; the default is the disk size that SkyPilot picks), `spot` (`True` or `False`; the default is `False`; any other value is refused). The cluster name is `build_host`. |
| `slurm` | The keys of the `ssh` block, including `control_persist`, and `cpus`, `memory` and `scratch` (the job asks Slurm for cores, memory and scratch disk). `work_root` is refused, because jobs run in the login folder. `build_host` is the ssh alias of the head node. |
| `ssh` | `address`, `user`, `port`, `identity`, `work_root` (empty, `~/` and a clean relative path, or a clean absolute path; a root with `..`, `.`, a doubled slash or a trailing slash is refused at load), `known_hosts` (`strict`, the default, or `accept-new`; a host key that changes is always refused), `control_persist` (see below). `build_host` is the ssh alias, so the ssh config of the user applies. The alias holds a letter, then letters, digits, dots and hyphens, with no trailing dot, no `..` and no `.-`, so a gcloud alias such as `rig.us-central1-a.bench` is allowed. |

#### One ssh connection for many calls

The `ssh` and `slurm` providers share one ssh connection between the calls to a host. ssh does the sharing (`ControlMaster=auto`, `ControlPersist` and `ControlPath`), so the first call opens the connection and the next calls join it. A read of the host, such as `Status`, makes several calls, and each call used to open its own connection.

- `control_persist` is the idle time after which the connection ends, as a whole number of seconds such as `"60s"`. The default is `"60s"`. The value `"0"` turns the sharing off, so each call opens its own connection. A negative value, text that is not a duration, and a value that is not a whole number of seconds are refused, and the refusal names the key.
- The connection ends by itself after the idle time, also when the engine stops. beehest runs no cleanup at exit.
- The socket lives in the folder `ssh-control` in the state folder. beehest makes it with mode 0700 and refuses a folder that is a link, that another user owns, or that has another mode. The refusal names `control_persist`. An owner connection in another folder, for example one with agent forwarding, is never joined.
- beehest makes the folder only for a host that shares a connection: `control_persist` above zero, and no `credentials = "none"`. A host that shares nothing, and `beehest check config` of such a host, never touch the state folder, so `"0"` always gets a host past a bad folder.
- A socket path has a length limit. ssh adds 17 bytes to the path while it connects, and the path must be shorter than the 104 bytes of `sun_path` on macOS: 103 bytes bind, and 104 bytes fail. If the state folder makes the total path 104 bytes or more, the host is refused at load. Set `control_persist` to `"0"`, or set `BEEHEST_STATE_DIR` to a shorter folder.
- A host declared `credentials = "none"` gets no sharing, whatever `control_persist` says. The `skypilot` provider has no ssh block and is unchanged.

#### Size by queue length

Only the `skypilot` provider starts a machine, so only it has a size. The `ssh` and `slurm` blocks refuse `instance_sizes` as an unknown key when the project loads.

- `instance_sizes` is a table of rows that are separated by commas. Each row but the last is `<limit>:<type>`, and the last row is a bare `<type>`. Example: `"3:n2-standard-4,n2-standard-16"`.
- A row takes a queue of up to `<limit>` jobs. The last row takes every longer queue, so no queue length has no size.
- The limits are whole numbers above zero, and each limit is above the one before it. A table that breaks a rule is refused when the host is built (`beehest check config` builds it), and the refusal names the key.
- `instance_type` is the table of one row. Set `instance_type` or `instance_sizes`, never both: the refusal names both keys.
- Only a host whose block has an `instance_sizes` table is deferred. A `skypilot` block with `instance_type` alone, or with no size key, starts at `host_up`.
- `host_up` on an absent host with an `instance_sizes` table starts nothing. It records `deferred` and the cluster. At that point no gate exists, so the queue length is 0 and cannot size the host.
- A gate on any host starts the host when the host is absent, so the rerun of a gate after a host loss, or after the idle watchdog deleted the host, finds a host. A host that is up starts nothing. Only a deferred host reads the queue for its size.
- The first gate that is placed on the cluster starts the host. It takes the count of the gates that already wait or run on the cluster in the gate queue (`slots:gate:<count>`, the partition of the cluster). The count covers every project that shares the cluster. No second counter exists.
- The start is a recorded step of the gate (`gate:host`). A replay reads the record and starts no second host.
- A gate makes one read of the state of its host, with no lock. A host that is not absent starts nothing, and the gate takes no lock and waits for none. The read is one more call to the provider for each gate. Each provider reads these commands:
  - `skypilot`: `sky status -r -o json <cluster>`. If the cluster is listed, it then runs a `sh` script that asks whether `.beehest/draining` exists, and `df -P -k .` with `df -P -i .`, on the head node over ssh.
  - `ssh`: `pwd -P` for the login folder unless `work_root` is an absolute path, `test -d <work root>` when `work_root` is set, then `df -P -k <work root>` with `df -P -i <work root>`, and a `sh` script that reads `<work root>/.beehest/drain`.
  - `slurm`: `sinfo -h -N -o %T` and `df -P -k .` on the head node.
- Only a host that is absent makes the gate take the placement lock of the engine and read the state a second time. If the host is still absent, the gate starts it. Two gates that are placed at once start one host, because the second gate finds the host up on its second read. The cost: while a slow start runs (`sky launch` can take minutes), the placement of every other gate of the engine waits for it.
- A read of the state that fails ends the gate with the error `ErrDiskRead`, which is not retried. The refusal of the job at its submit gives the same error.
- An `ssh` or `slurm` host that does not answer is unreachable, not absent: beehest cannot start the machine of the owner. The read ends the gate with `ErrDiskRead`, and the gate takes no lock and starts nothing.
- The run that placed the gate owns the host that the gate started. `host_teardown` stops it as it stops a host that `host_up` started, and the idle watchdog stays a backstop.
- A chain of passes owns the host once. The engine writes the host into the row of each next pass: whether the chain launched it, and the cluster. A later pass starts no host, and only the pass that ends the chain stops it. A chain has one host: a `host_up` in a later pass that names another cluster than the row fails with an error that names both. A pass whose `finish` fails after `host_teardown` refused to stop the host ends the chain, so the engine then stops the host the chain launched.
- Only a gate starts a deferred host. The batch library gates through the same `gate` call. A `command` call that needs the host before any gate fails until a gate has started it.
- A host that is up keeps its size. `host_up` never resizes it. The next size is picked when the host is absent again, after the idle watchdog or `host_teardown` deleted it.
- A queue that cannot be read ends the gate with an error. No host starts at a guessed size.
- `ssh` and `slurm` have no table. `host_up` checks and records them, and a gate on one that does not answer ends with the error of the read.
- Every gate on a host records the step `gate:host`, behind the DBOS patch `gate-starts-an-absent-host`. A gate that an older build recorded replays on the older rule: only a host with an `instance_sizes` table has the step. The gate module keeps its version.

#### The build_host key

The key `build_host` is the one declaration of the hosts of a project: a name, or a list of names that share the `host` block. The first name is the default. The gate key holds the whole list, and the digest of the key is in the `beehest/gate` status, so a pass on one host is reused on the others. Every host in one list must therefore match in architecture and toolchain.

- A run chooses another with the `host` argument of `host_up`, and the step records the cluster. A call of `host_up` with no name records the default host.
- A run that never calls `host_up` has its gates placed: each gate goes to a declared host that is up and under its own load limits, with the most free gate slots. Of equal hosts, the one with the lower load per core wins, then the one declared first (see the gate design, `gate:place`). To keep the old behaviour, declare one host or call `host_up`.
- The gate, its key, each `command` call with a `host`, and `host_teardown` read that record, so a resume uses the same cluster.
- A resume reads the cluster from the replayed record of `host_up` for every later step.
- `"local"` is the only name of a project that builds here. `host_up(host = "local")` starts nothing there and records `local`, and a cluster name is refused.
- A list may hold `"local"` beside a cluster only when `host` is a dict, as in `build_host = ["local", "box"], host = {"box": host(..., credentials = "none")}`. The dict can also hold a block for `"local"`. An own run then builds here, and a run that holds a foreign item builds on `box` (see [trust](trust.md)).
- When each cluster has its own block in a `host` dict, no gate is placed: the gate runs on the cluster of its run, and its key holds that cluster alone, so a pass on one cluster stands for no other.
- If the project file no longer declares the recorded cluster, the gate, the command and `host_teardown` refuse it with an error that lists the declared hosts.
- A host that `host_up` recorded never changes for the run. Only a run that recorded none has its gates placed.
- The placement lock covers only the gates that are placed. A gate on a host that `host_up` recorded and a `command` job queue into the same host partition without the lock, so a free slot that a placed gate read can be taken before its job queues.
