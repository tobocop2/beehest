---
type: Decision
title: Dbos And Secrets
x-ai-rulez:
  kind: rule
  id: dbos-and-secrets
  metadata:
    priority: critical
---

# DBOS configuration and secrets

DBOS Transact Go stores workflow state in SQLite, or in Postgres when `BEEHEST_DATABASE_URL` is set. Set it up as follows. Pin the DBOS version in `go.mod` and keep `go.sum`.

## Enforced now

- `depguard` denies `go.dbos.dev/dbos-enterprise-go` everywhere. It denies `github.com/dbos-inc/dbos-transact-golang` outside `internal/flow`.
- `go.mod` requires the upstream DBOS module and has no `replace` and no `exclude` line, because `go install` refuses such a module. `TestGoInstall_TheModuleHasNoReplaceAndNoExcludeLine` holds it.
- A message to a run goes through `internal/inbox`. No product code calls `dbos.Send` or `dbos.Recv`, because a rewind of DBOS deletes the unread messages of the run.
- `make deps` runs `go list -deps ./...` and fails if the list has `go.dbos.dev`, `mvdan.cc/sh/v3/interp` or `github.com/spf13/viper`. It also fails if `THIRD_PARTY_NOTICES` is not current, or a linked library has no allowed licence. `net/http` and `crypto/tls` are allowed in dependencies, because DBOS links both: `crypto/tls` through its Postgres driver, and `net/http` through an enterprise entitlement check that runs only when auto-upgrade is on. beehest's own code never imports `net/http`; the `depguard` rule `no-http-client` refuses it outside tests. The test that stands for the network ban: `TestRun_OpensNoNetworkSocket` runs the engine over fakes and fails if the process holds an inet socket. cobra is allowed: it is the CLI framework, and its core imports neither `net/http` nor `crypto/tls`. The DBOS security report names cobra as a dependency to avoid; this rule keeps the part of that rule that closes the network and drops the rest.
- `make vuln` runs `govulncheck`. A reachable finding fails the gate. `go.mod` pins `toolchain go1.27.3` or later for the standard-library fixes.

## Process rules (`internal/flow` now exists; each rule names the test that holds it)

- Set `umask 077` and create the state folder with `os.MkdirAll(stateDir, 0o700)` before `dbos.NewContext`. A test checks the modes of `dbos.db`, `-wal` and `-shm`.
- On SQLite, pass an absolute `sqlite:` URL inside that folder. On Postgres, pass the pool that the engine opened from `BEEHEST_DATABASE_URL`, and never let DBOS read its own database variable. Leave `ConductorURL` and `ConductorAPIKey` empty, so DBOS makes no outgoing connection. Register no schedule. Use the default JSON serializer.
- Set `ApplicationVersion` to a string beehest owns, not the binary hash. Set `ExecutorID` to `local`. Set `EnablePatching` to false. Set `SkipMigrations` to false, except for a read-only inspector that must not create the file.
- At start, refuse to start if any `DBOS__*` variable is set, and refuse for `DBOS_DOMAIN` and `DBOS_SYSTEM_DATABASE_URL`. The report lists `DBOS__CLOUD`, `DBOS__CONDUCTOR_APP_NAME`, `DBOS__CONDUCTOR_KEY`, `DBOS__CONDUCTOR_URL`, `DBOS__APPVERSION`, `DBOS__VMID` and `DBOS__APPID`. A test sets each and expects the refusal.
- Do not run the `dbos` CLI against the state file.

## Secrets (prose only until a test can check them)

- Never pass or return a secret through a workflow input, a step output, an event, a message or an error text. A secret stays in the process that reads it from the environment or the keychain.
- Pass the DBOS logger a `*slog.Logger` that writes to a 0600 file at level INFO or higher and redacts step errors. Pass each step error through the one redactor before it returns to DBOS, because DBOS stores its text. A test feeds a step error that holds a token and checks the log file, the stored step error and the stored workflow error.
- Delete finished workflows that are older than 7 days with `DeleteWorkflows`. Failed and cancelled runs stay.
