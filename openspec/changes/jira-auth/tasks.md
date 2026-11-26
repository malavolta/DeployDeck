# Tasks: Jira Auth

Strict TDD: every code task is RED (failing test first) then GREEN (minimal code). Source of truth: `odd/tasks/jira-auth.md` (S1 to S9). T1 is commit `4498fa7`; T2 is the commands, the doctor check and the documentation; T4 is the fixes from the independent verification (log entry L8); T3 is the independent verification.

## Phase 1: Configuration (S2) — T1

- [x] 1.1 RED: `internal/config/jira_test.go`: an omitted section is valid; each rejected `server` shape (`http://`, no host, user info, query, fragment, a path other than empty or `/`); a missing `server` when `project` is set; an invalid `project` key; the exact error texts.
- [x] 1.2 GREEN: `internal/config/jira.go` with `JiraConfig`, `Configured()`, `Host()` and `validateJira`; the `Jira` field in `config.go`; the call in `validate.go`.

## Phase 2: Credential store (S3) — T1

- [x] 2.1 RED: `internal/secret/secret_test.go`: the `Store` contract (get, set replaces, delete, `ErrNotFound`) against the in-memory store and against the keyring store over the library's in-process mock (`keyring.MockInit`).
- [x] 2.2 GREEN: `internal/secret` with `Store`, `ErrNotFound`, `NewMemory()` and `NewKeyring()` over `github.com/zalando/go-keyring`. This package is the only importer of the library.

## Phase 3: Credential resolution (S4) — T1

- [x] 3.1 RED: `internal/jira/credentials_test.go`: environment wins when both variables are set; exactly one set is an error; store entry next; no credentials is not an error; an unreadable entry; `JIRA_API_TOKEN` is ignored; `Credentials` redacts the token under every `fmt` verb and in JSON.
- [x] 3.2 GREEN: `internal/jira/credentials.go` with `Credentials`, `Source`, `Resolve`, `Save` and `Forget`.

## Phase 4: REST client (S5) — T1

- [x] 4.1 RED: `internal/jira/client_test.go` and `client_internal_test.go`: identity `200`, `401`, `403`, other statuses; project `200`, `404`, other; https only; redirects refused; 1 MiB body limit; 15-second timeout; `Accept: application/json`; no error contains the token or the `Authorization` header.
- [x] 4.2 GREEN: `internal/jira/client.go` with `NewClient`, `Myself`, `ProjectVisible` and `ErrUnauthorized`.

## Phase 5: Commands (S1, S6, S7, S8) — T2

- [x] 5.1 RED: `cmd/deploydeck/jira_test.go`: `login` interactive path, `--email`, `--token-stdin`, every input error, missing `jira.server`, rejected, project not visible, no project, replacing an entry, a failing store; `logout` with and without an entry; `status` for each source and each failure; exact stdout and error texts. Fails to compile.
- [x] 5.2 RED: a leak assertion (token and base64 of `email:token`) run on stdout, stderr and the error of every `login` and `status` path, plus a server that echoes `Authorization` and a store whose error quotes its value.
- [x] 5.3 GREEN: `cmd/deploydeck/jira.go` with `jiraDeps`, `newJiraCmd`, `runJiraLogin`, `runJiraLogout`, `runJiraStatus` and the redactor; `golang.org/x/term` for the hidden prompt.
- [x] 5.4 GREEN: `cmd/deploydeck/main.go`: `Deps.Jira`, registration on the root, `defaultJiraDeps` wired in `main()`. A command tree without `Deps.Jira` fails instead of reaching the keychain.
- [x] 5.5 RED+GREEN: a positional argument or a malformed flag of `jira login` is rejected with a fixed message that does not quote the input (found by the leak assertion).

## Phase 6: Doctor check (S9) — T2

- [x] 6.1 RED: `internal/prereq/checker_jira_test.go`: one case per outcome with a fake connector and session (not configured, no connector, no credentials, rejected, project not visible, unreachable, ok with and without project); none blocking; `Check()` includes the check after the AI check.
- [x] 6.2 GREEN: `internal/prereq/checker_jira.go` (`JiraSession`, `CheckJira`), the `Jira` field in `checker.go`, registration in `checker_check.go`.
- [x] 6.3 RED+GREEN: `composeJiraConnect` in `cmd/deploydeck/jira.go`, wired in `defaultChecker` only when `jira.server` is set.

## Phase 7: Documentation — T2

- [x] 7.1 `README.md`: the "Jira" section (what the credentials are used for, the `jira:` block, the three commands, where the token is stored per operating system, the environment variables, `--token-stdin`, how to create a classic API token) and the command list.
- [x] 7.2 `docs/HISTORIAS.md`: HU-022 after HU-020, plus its rows in the order list, the estimate table and the e2e index.
- [x] 7.3 `openspec/changes/jira-auth/`: proposal, design with the threat matrix, tasks and the `jira-auth` spec.

## Phase 8: Fixes from the independent verification (S4, S5, S5b, S6, S9) — T4

- [x] 8.1 RED+GREEN (S5b): `JiraConfig.Validate()` exported from `internal/config/jira.go` (`Config.Validate` keeps calling it); `loadJiraConfig` calls it right after loading, so `jira login|logout|status` fail with `<command>: config: jira.…` before any prompt, request or store access.
- [x] 8.2 RED+GREEN (S4): `jira.EnvHost` (`DEPLOYDECK_JIRA_HOST`); `Resolve` uses the environment only when the three variables are set and the host equals the configured server's (case-insensitive); some-but-not-all and a different host are errors; the store hint, README, HU-022 and this change's spec and design name the three variables.
- [x] 8.3 RED+GREEN (S5): `Myself` requires a non-empty `accountId`; `ProjectVisible` refuses a key that does not match `^[A-Z][A-Z0-9_]+$` with `jira: invalid project key` and sends no request.
- [x] 8.4 RED+GREEN (S6): `--token-stdin` with standard input a terminal reads the token through the hidden reader.
- [x] 8.5 RED+GREEN (S9): a credential-resolution error is reported by the doctor as `Jira credentials problem: <error>`; request failures keep `could not reach Jira: <error>`.
- [x] 8.6 RED+GREEN: the redactor also covers the JSON-escaped form of the token and of the base64 of `email:token`.
- [x] 8.7 Probes pinning verified behavior: a failed login keeps the previous entry byte-identical; `status` never asks for the project nor prints a check mark when identity failed.

## Phase 9: Verification — T3

- [ ] 9.1 Independent security verification of S1 to S9, a real check against `giss.atlassian.net`, and the full suite.
