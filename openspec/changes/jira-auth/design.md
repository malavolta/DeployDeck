# Design: Jira Auth

## Technical Approach

The token lives in the operating system's credential store and is reached only through `internal/secret.Store`. `internal/jira` resolves credentials (environment, then store) and talks to Jira Cloud REST v3 with HTTP Basic auth over https. `cmd/deploydeck/jira.go` composes both into `jira login`, `jira logout` and `jira status`, and `internal/prereq` gains a non-blocking `CheckJira` fed by an injected connector. Every collaborator that touches the outside world (store, environment, HTTP client, standard input, terminal) is a parameter, so no test reaches the real keychain, the real network or a real terminal.

## Verified Facts

| Fact | Evidence |
|---|---|
| `go-keyring` on macOS passes the secret on the standard input of `/usr/bin/security -i`, not in its arguments | `odd/tasks/jira-auth.md` S3 (verified 2026-11-26) |
| The macOS Keychain's own prompt truncates a secret at 128 characters; Atlassian API tokens are 192 | Reason `login` reads the token itself |
| Jira answers a search made with rejected credentials with `200` and zero results | Reason identity is always checked with `GET /rest/api/3/myself` |
| A stale `JIRA_API_TOKEN` in the environment made an earlier check look authenticated | Reason that variable is not read |
| `httptest` TLS server URLs (`https://127.0.0.1:<port>`) pass the `jira.server` validation | `internal/config/jira.go`, `cmd/deploydeck/jira_test.go` |
| Errors reach the process exit code through `exitCodeFor`: any plain error is exit 1 | `cmd/deploydeck/main.go` |
| `cobra.NoArgs` and pflag parse errors quote the offending argument or value | Observed in the leak tests; `jira login` replaces both with fixed messages |

## Architecture Decisions

| Decision | Options | Tradeoff | Choice |
|---|---|---|---|
| Where the token is stored | OS credential store; an encrypted file; a plain file with `0600` | A file can be copied, committed or backed up; encryption needs a key that has the same problem | **OS credential store**, one entry per server: service `deploydeck-jira`, account = server host, value = `{"email":"…","token":"…"}` |
| When there is no store | Fall back to a file; fail | A silent file fallback defeats the point | **Fail** with `jira login: saving the token: <cause>` and a hint naming the three environment variables |
| How the token enters `login` | A `--token` flag; a hidden prompt; standard input | A flag puts the token in the argument list and the shell history | **Hidden prompt** by default, `--token-stdin` for scripts. No flag or argument takes the token |
| Who prompts for the token | The Keychain's prompt; DeployDeck | The Keychain prompt truncates at 128 characters | **DeployDeck** (`golang.org/x/term`, echo off) |
| Verify before or after saving | Save then verify; verify then save | Saving first can leave a rejected token in the store | **Verify first**: identity, then the project when `jira.project` is set |
| Which credentials `login` verifies | The store or environment; what was just typed | Verifying ambient credentials would validate the wrong ones | **What was just typed**, never the store or the environment |
| Environment variables | `JIRA_API_TOKEN`; DeployDeck-specific names | A generic name is shared with other tools and goes stale | `DEPLOYDECK_JIRA_HOST` + `DEPLOYDECK_JIRA_EMAIL` + `DEPLOYDECK_JIRA_TOKEN`, all three or none |
| Which server environment credentials are for | Any configured server; one named host | `jira.server` comes from the repository's `deploydeck.yaml`, which a cloned repository controls: unbound ambient credentials would be sent wherever it points | **One host**: used only when `DEPLOYDECK_JIRA_HOST` equals the configured server's host (case-insensitive); a different host is an error naming the two hosts, never a fallback to the store |
| Where the `jira:` section is validated for the commands | Trust `config.Load`; validate in the commands | `config.Load` does not validate, so a server with a path or a project such as `..` would be accepted | **In the commands**: `JiraConfig.Validate()` right after loading, before any prompt, request or store access; the client also refuses a project key that is not `^[A-Z][A-Z0-9_]+$` |
| How commands get collaborators | Built in each constructor; through `Deps` | Built-in production values would let a test reach the keychain by executing a command | `Deps.Jira func() jiraDeps`; `nil` fails with `jira: no dependencies configured` |
| How the doctor check reaches Jira | `prereq` builds store and client; an injected connector | The first makes `prereq` depend on the keychain | **Injected**: `Checker.Jira func(config.JiraConfig) (JiraSession, jira.Source, error)`, wired in `defaultChecker` only when `jira.server` is set |
| Where prompts go | stdout; stderr | Prompts on stdout would mix with the result | **stderr**; stdout carries only the result lines |

## Data Flow

```
jira login
  resolveRoots -> cfg.Jira            (jira.server missing -> error)
  flag checks                          (--token-stdin needs --email; no terminal needs --token-stdin)
  e-mail: --email | prompt on stderr + line from stdin
  token:  --token-stdin (first line) | hidden prompt
  emptiness checks
  jira.NewClient(server, typed credentials)
  Myself                               (401/403 -> rejected, nothing saved)
  ProjectVisible  [if jira.project]    (404 -> not visible, nothing saved)
  jira.Save(host, store)               (failure -> hint on stderr, error)
  success lines on stdout

jira status
  resolveRoots -> cfg.Jira
  jira.Resolve(host, getenv, store)    (one variable only -> error; none -> "ninguna", exit 1)
  Myself -> ProjectVisible             (same two checks; exit 1 when either says no)

jira logout
  resolveRoots -> cfg.Jira -> jira.Forget(host, store)   (absent entry is exit 0)

doctor
  Checker.CheckJira: jira.server unset -> skipped (OK)
                     Checker.Jira(cfg) -> no session -> warning
                     Myself -> ProjectVisible -> OK | warning (never blocking)
```

## File Changes

| File | Action | Description |
|---|---|---|
| `internal/config/jira.go` | Create | `JiraConfig` (`Server`, `Project`), `Configured()`, `Host()`, `validateJira` |
| `internal/config/config.go`, `validate.go` | Modify | The `Jira` field and its validation call |
| `internal/secret/secret.go`, `keyring.go`, `memory.go` | Create | `Store`, `ErrNotFound`, `NewKeyring()`, `NewMemory()` |
| `internal/jira/credentials.go` | Create | `Credentials`, `Source`, `Resolve`, `Save`, `Forget` |
| `internal/jira/client.go` | Create | `NewClient`, `Myself`, `ProjectVisible`, `ErrUnauthorized` |
| `cmd/deploydeck/jira.go` | Create | `newJiraCmd`, `jiraDeps`, `defaultJiraDeps`, `runJiraLogin`, `runJiraLogout`, `runJiraStatus`, `composeJiraConnect`, the redactor |
| `cmd/deploydeck/main.go` | Modify | `Deps.Jira`, command registration, `defaultChecker` wiring |
| `internal/prereq/checker_jira.go` | Create | `JiraSession`, `CheckJira` |
| `internal/prereq/checker.go`, `checker_check.go` | Modify | The `Jira` field; `CheckJira` registered after `CheckAI` |
| `README.md`, `docs/HISTORIAS.md` | Modify | The "Jira" section; HU-022 and its index rows |

Boundaries: `internal/secret` is the only importer of `go-keyring`. `internal/jira` is the only package that sends a request to Jira. `secret.NewKeyring()` is called only from `defaultJiraDeps` and `defaultChecker`, both production wiring.

## Testing Strategy (Strict TDD)

| Layer | What | Approach |
|---|---|---|
| Unit | `jira:` validation | Table cases for every rejected server shape and project key |
| Unit | `secret.Store` | Contract tests against the in-memory store, and against the keyring store over `go-keyring`'s in-process mock (`keyring.MockInit`), never the real credential store |
| Unit | `jira.Resolve`, `Save`, `Forget` | Injected `getenv` and memory store; all-three-or-none rule; host binding (match, case, port, mismatch); unreadable entry |
| Unit | `jira.Client` | `httptest` TLS server: statuses, redirect refusal, body limit, timeout, token-free errors, redaction under every `fmt` verb |
| Command | `runJiraLogin`, `runJiraLogout`, `runJiraStatus` | Memory store, injected environment, fake terminal, `httptest` TLS server recording paths; exact stdout, exact errors, store contents |
| Command | The cobra tree | `Deps.Jira` injected; flags, registration, exit code; `Deps{}` proves there is no keychain fallback |
| Leak | Every login and status path | One assertion on stdout, stderr and the error for the token and the base64 of `email:token`, including a server that echoes `Authorization` and a store whose error quotes its value |
| Unit | `CheckJira` | Fake connector and session: one case per outcome, none blocking |

## Threat Matrix

| Threat | Mitigation | Evidence |
|---|---|---|
| Token in the argument list or shell history | No flag or argument takes the token: it is read at a hidden prompt or from standard input with `--token-stdin`. The keyring library hands the secret to `security` on standard input | `TestJiraCmd_LoginTakesNoTokenArgument` |
| A token pasted on the command line by mistake is echoed back | `jira login` rejects positional arguments and malformed flags with fixed messages that never quote the input | `TestJiraCmd_LoginTakesNoTokenArgument` |
| Token in logs or errors | Nothing logs. `jira.Credentials` and `jira.Client` redact under every `fmt` verb. Client errors name the path only, never headers, and drop decode errors. The commands pass every error and every remote string through a redactor that removes the token and the base64 of `email:token` | `internal/jira` tests; `assertNoLeak` on every command test; `TestJiraLogin_NoLeak_HostileCollaborators` |
| Token in a file | Stored only in the OS credential store. Never in `deploydeck.yaml`, `.deploydeck/` or a run artifact. A store failure is an error, never a file fallback | `TestJiraLogin_StoreFails_ErrorHintAndNoSuccessLine` |
| Clear-text transport | `jira.server` must be `https` (config validation) and `jira.NewClient` rejects anything else again | `internal/config/jira_test.go`, `internal/jira/client_test.go` |
| Redirect to another host | The client never follows redirects; a 3xx is reported as an unexpected status, so credentials only reach the configured host | `internal/jira/client_test.go` |
| Ambient credentials sent to another host | Environment credentials are bound to one server: `DEPLOYDECK_JIRA_HOST`, `DEPLOYDECK_JIRA_EMAIL` and `DEPLOYDECK_JIRA_TOKEN` are used only when all three are set and `DEPLOYDECK_JIRA_HOST` equals the host of `jira.server` (case-insensitive). A different host fails with `jira: DEPLOYDECK_JIRA_HOST is %q but jira.server is %q; refusing to send the credentials` (the two hosts, never the e-mail or token), sends no request and does not fall back to the store. So `deploydeck doctor` or `jira status` in a cloned repository whose `deploydeck.yaml` names another https host does not receive the token; the doctor reports `Jira credentials problem: <error>` | `TestResolve_EnvironmentHostMismatchIsAnError`, `TestJiraStatus_EnvironmentHostMismatch_SendsNothing`, `TestComposeJiraConnect_BacksTheDoctorCheck` |
| An invalid `jira:` section reaches the commands | The three commands validate the section right after loading (`jira login: config: jira.server …`), before any prompt, request or store access. The client refuses a project key that does not match `^[A-Z][A-Z0-9_]+$` and sends nothing | `TestJiraCommands_RejectInvalidJiraConfig`, `TestProjectVisible_InvalidKeySendsNothing` |
| A `200` that is not an identity is taken as "authenticated" | `Myself` requires a non-empty `accountId`; `{}`, `null` or a body without it is `jira: malformed response from /rest/api/3/myself` | `TestMyself_MalformedBody` |
| A token typed for `--token-stdin` at a terminal stays on screen | With `--token-stdin` and standard input a terminal, the token is read with echo off, not through the echoing line reader | `TestJiraLogin_TokenStdin_AtATerminal_ReadsHidden` |
| A store error quotes the JSON value, with the token JSON-escaped | The redactor also removes the JSON-escaped form (with and without HTML escaping) of the token and of the base64 of `email:token` | `TestJiraLogin_NoLeak_StoreErrorQuotesJSONEscapedToken`, `TestJiraRedactor_JSONEscapedForms` |
| A stale ambient variable gives a false "authenticated" | `JIRA_API_TOKEN` is not read. Only `DEPLOYDECK_JIRA_HOST` + `DEPLOYDECK_JIRA_EMAIL` + `DEPLOYDECK_JIRA_TOKEN`, all three or none. `status` and `doctor` name the source of the credentials. `login` verifies what was typed, never ambient credentials | `internal/jira/credentials_test.go`, `TestJiraLogin_UsesTypedCredentials_NotStoreNorEnvironment` |
| Jira answers `200` to rejected credentials on search | Identity is always checked with `GET /rest/api/3/myself`, which answers `401`/`403`. No check is built on a search | `internal/jira/client_test.go` |
| The Keychain prompt truncates at 128 characters | DeployDeck reads the 192-character token itself and writes it through the keyring library, never through the Keychain's prompt | Design decision above |
| No credential store available | `login` fails with `saving the token: <cause>` and a hint naming the three environment variables; `status` and `doctor` then read the environment | `TestJiraLogin_StoreFails_ErrorHintAndNoSuccessLine`, `TestJiraStatus_EnvironmentSource_WinsOverStore` |
| Terminal escape sequences in a remote display name | Control characters are dropped from the display name before it is printed | `printable` in `cmd/deploydeck/jira.go` |
| A hostile or huge response | At most 1 MiB of a body is read, and only for a `200`; 15-second timeout | `internal/jira/client_test.go` |

## Migration / Rollout

No migration is required. The `jira:` section is optional: a config without it loads and validates unchanged, the doctor check reports `Jira check skipped (jira is not configured)`, and no keychain access happens.

## Open Questions

- The TUI prerequisite screen builds its checker without the Jira connector, so it reports the Jira check as skipped. Whether the TUI should run it (a network call and a keychain read on startup) is left for a later change.
