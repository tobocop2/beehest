# Run beehest serve

`beehest serve` keeps one engine up on the state folder, in the foreground. It starts no daemon, forks no process and writes no pid file. The service manager of the machine starts it and restarts it.

## What the command does

The command opens the engine and resumes the open runs of this build. It applies the review poll, then waits. The engine fires no other schedule.

`beehest run <item>` on the same state folder gives its item to this engine and prints the result. The `agents.max_concurrent` limit applies to the runs of both commands. The `beehest run` command exits when its item ends, and `beehest serve` stays up.

`beehest serve` takes the same `--config` flag as `beehest run`. It takes no item.

## Keep the machine awake

While a run is active, `beehest serve` holds the sleep lock of the system, so an idle machine does not sleep in the middle of a round. It uses `caffeinate -i` on macOS and `systemd-inhibit --what=idle` on Linux. It needs no setting.

A run is active while it works or waits on the clock, such as for a `sleep` or for a login limit to reset. A run that waits for a person is not active: one that asks a question, or waits for you to merge. A machine that sleeps then reads a new comment on a pull request only after it wakes. A run that stopped at a cost cap is active, because it looks at the cap again on the clock. A run that waits in `gather` or in `first_of` for its child runs counts through them, so it is not active while each of them waits for a person. A `gather` or a `first_of` with a `timeout` is active, because it waits on the clock, and so is a `first_of` that has no open child run left.

The lock holds on battery too. It does not stop a sleep that you ask for, and a closed laptop lid can still put the machine to sleep. A wait that ends while the machine sleeps ends soon after it wakes.

The lock ends when no run is active and when `beehest serve` ends, however it ends. If the lock program is missing or fails, `beehest serve` writes one line and goes on. Only `beehest serve` holds the lock: a `beehest run` with no `beehest serve` does not.

## Stop and restart

SIGINT, SIGHUP and SIGTERM stop the engine once and exit with code 0. The open runs stay open, and the next engine resumes them. A second SIGINT or SIGTERM during the stop exits at once with code 130. If the stop comes while the engine opens its stores, the start ends and the command exits with code 0. If that start cannot clean up, the command prints the errors and exits with code 1. If the stop comes later in the start, before the engine resumes the open runs, the start ends too: no run starts, and the command exits with code 0. This includes the 8 seconds that an engine on Postgres waits before it resumes open runs. If the Postgres database does not answer, the stop takes up to about 20 seconds and says that the open runs stay open. If a worker still waits for the database then, the command exits with code 1. The command also exits with code 1 if an agent or a command did not end with the stop, and the message names it. The state folder and, on Postgres, the database stay locked until that work ends or the process ends, so no other engine writes there at the same time. A SIGINT or SIGHUP that was ignored when `beehest` started, as under `nohup`, stops nothing. A closed terminal, also the terminal of an ssh session, sends SIGHUP and so stops serve. To keep serve running, start it with `nohup` or as a service.

If another engine holds the state folder, `beehest serve` exits with code 1 and says: "another beehest engine owns this state folder". On Postgres, one engine also owns the database. If another engine holds the database, even from another state folder, `beehest serve` exits with code 1 and says: "another engine holds this database". If the launch fails, it also exits with code 1. A SIGINT or SIGTERM while the engine stops after a failed launch exits at once with code 130, and the command prints the failure.

A build that differs from the build of the engine cannot join it. After an upgrade, restart `beehest serve`.

The first start of the new build migrates the store, and going back to an older build after that is not supported. Copy the store before the upgrade. If the new build refuses the ledger, do what the message says: on SQLite, move `ledger.db`, `dbos.db` and `inbox.db` away together, with their `-wal` and `-shm` files. On Postgres, set `BEEHEST_DATABASE_URL` to a new database. The new store has no record of the earlier runs and rounds. A new Postgres database also holds none of the items of the local tracker. Add them again with `beehest item add`.

`beehest serve` reads the config folder and the `BEEHEST_` environment variables that set config values (for example `BEEHEST_AGENTS_*`, `BEEHEST_REVIEW_POLL_MINUTES` and `BEEHEST_POOL_<window>_MAX`) once, at its start. If you change a value in the folder, or run a command with another value in one of these variables, `beehest run` and `beehest round continue` refuse to start a new run, and the message names both causes and says to restart `beehest serve`. A refused start changes nothing: with `--on-open replace`, the open run of the item stays open. A change that only edits a comment does not count. An open run keeps the config that it started with and still joins. `beehest status` shows a `config:` line while the config of the command differs from the config of the engine.

## When Postgres goes away

A short break of the database, such as a restart of the server, does not stop the engine or its agents. The engine keeps its lock or takes it again, and writes "the database is back" to `flow.log`. The engine stops with code 1 after 75 seconds without an answer of the database, or when another engine took the database in the break. An answer that takes more than 10 seconds counts as no answer, so the engine also stops on a link that slow. The message names the reason and the next step, and the open runs stay open. After a start on Postgres with open runs, the engine waits 8 seconds before it resumes them. Each engine uses one connection for its lock and one that looks at the lock.

## Check the engine

Run `beehest status`. While the engine runs, the output has the line `engine: serve, pid <N>, since <time>`. Otherwise it has the line `no engine runs`. The lock on the state folder decides which line shows. The file `engine.info` only describes the engine.

## Turn on the review poll

The review poll is off while `agents.review_poll_minutes` is 0. Under `beehest serve`, set `agents.review_poll_minutes` to 60.

## Sample launchd file

Save the file as `~/Library/LaunchAgents/dev.beehest.serve.plist`. Then run `launchctl load ~/Library/LaunchAgents/dev.beehest.serve.plist`.

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>dev.beehest.serve</string>
  <key>ProgramArguments</key>
  <array>
    <string>/usr/local/bin/beehest</string>
    <string>serve</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>BEEHEST_CONFIG</key>
    <string>/Users/you/.config/beehest</string>
    <key>BEEHEST_STATE_DIR</key>
    <string>/Users/you/.local/state/beehest</string>
  </dict>
  <key>KeepAlive</key>
  <true/>
  <key>RunAtLoad</key>
  <true/>
  <key>StandardErrorPath</key>
  <string>/Users/you/Library/Logs/beehest-serve.log</string>
</dict>
</plist>
```

## Sample systemd unit

Save the file as `~/.config/systemd/user/beehest-serve.service`. Then run `systemctl --user enable --now beehest-serve`.

```ini
[Unit]
Description=beehest serve

[Service]
ExecStart=/usr/local/bin/beehest serve
Environment=BEEHEST_CONFIG=%h/.config/beehest
Environment=BEEHEST_STATE_DIR=%h/.local/state/beehest
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
```

systemd does not restart the unit after `systemctl --user stop`, whatever the exit code. A second engine that finds the state folder or the Postgres database busy exits with code 1, and the unit restarts it every 5 seconds until the first engine stops. The same restart brings an engine back that stopped because the database was away. After a cut of the network, the server holds the lock of the old engine until 90 to 100 seconds after the cut, and it refuses the starts in that time.
