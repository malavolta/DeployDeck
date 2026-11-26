# Proposal: Jira Auth

## Intent

DeployDeck is about to read Jira (HU-023 and later), which needs a Jira API token on every developer machine. The request, verbatim: "si alguien nuevo inicia tenemos que dar una opcion para pegar un token y que sea segura no ? y se guarda en pc tambien de forma segura si es windos o mac". A person starting from zero runs one command, pastes a token, and DeployDeck stores it safely on macOS, Windows and Linux, and says honestly whether Jira accepts it.

This is the first time DeployDeck handles a credential.

**Delivery phase:** Fase 5 Productizacion. HU-022, delivery 2 of `docs/PROPUESTA-RELEASE.md`.

## Scope

### In Scope
- An optional `jira:` section in `deploydeck.yaml` (`server`, `project`), validated only when present. No credential ever goes in the file.
- A credential-store boundary (`internal/secret`) over the operating system's store: macOS Keychain, Windows Credential Manager, Linux Secret Service.
- Credential resolution (`internal/jira`): `DEPLOYDECK_JIRA_HOST` + `DEPLOYDECK_JIRA_EMAIL` + `DEPLOYDECK_JIRA_TOKEN` first (used only when the host equals the configured server's), then the store entry of the configured server.
- A hardened Jira Cloud REST v3 client with exactly two calls: identity (`/rest/api/3/myself`) and project visibility (`/rest/api/3/project/<key>`).
- `deploydeck jira login [--email <e>] [--token-stdin]`, `deploydeck jira logout`, `deploydeck jira status`.
- A non-blocking `Jira` check in `deploydeck doctor`.
- Docs: a README "Jira" section and HU-022 in `docs/HISTORIAS.md`.

### Out of Scope
- Reading, showing or writing any Jira data (issues, transitions, comments). That is HU-023 and later.
- OAuth, scoped tokens, Jira Server / Data Center.
- A file-based fallback for the token.
- Reading `JIRA_API_TOKEN`.
- Showing the Jira check in the TUI prerequisite screen.

## Capabilities

### New Capabilities
- `jira-auth`: Jira configuration, credential storage and resolution, the identity and project checks, the three `jira` commands and the doctor check.

### Modified Capabilities
None. `deploydeck doctor` gains one informative check; no existing requirement of `prereq-check` changes.

## Approach

Three small packages with one job each, composed in `cmd/deploydeck`:

- `internal/secret` is the only importer of `github.com/zalando/go-keyring` and exposes a three-method `Store` interface plus an in-memory implementation for tests.
- `internal/jira` resolves credentials and is the only `net/http` boundary for Jira. Its credential and client types redact the token under every `fmt` verb, and none of its errors contain it.
- `cmd/deploydeck/jira.go` holds the three commands. Each `RunE` only gathers the working directory, flags and streams, and delegates to a core that receives the store, the environment, the HTTP client and the terminal by parameter.

`login` reads the token itself (hidden prompt or `--token-stdin`), verifies it against Jira and only then saves it.

## Affected Areas

| Area | Impact | Description |
|------|--------|-------------|
| `internal/config/jira.go`, `config.go`, `validate.go` | New / Modified | `JiraConfig`, its validation and `Host()` |
| `internal/secret/` | New | `Store`, keyring-backed and in-memory implementations |
| `internal/jira/` | New | Credential resolution, save/forget, REST client |
| `cmd/deploydeck/jira.go` | New | `jira login`, `logout`, `status`; doctor connector |
| `cmd/deploydeck/main.go` | Modified | Registers `jira`; `Deps.Jira`; wires the doctor connector |
| `internal/prereq/checker_jira.go`, `checker.go`, `checker_check.go` | New / Modified | `CheckJira`, the `Jira` connector field, registration after `CheckAI` |
| `go.mod`, `go.sum` | Modified | `github.com/zalando/go-keyring`, `golang.org/x/term` (and `golang.org/x/sys` raised by it) |
| `README.md`, `docs/HISTORIAS.md` | Modified | Documentation |

## Risks

| Risk | Likelihood | Mitigation |
|------|------------|------------|
| The token leaks through output, an error or a log | Med | Redacting types, token-free errors, a redactor in the commands, and a leak assertion on every command path in the tests |
| A check reports "authenticated" when Jira rejects the credentials | Med | Identity is always checked with `/myself`; `JIRA_API_TOKEN` is not read |
| No credential store on the machine (headless Linux, CI) | Med | `login` fails with a hint; the three environment variables are the supported alternative |
| Two new dependencies | Low | `go-keyring` is the library the GitHub CLI uses; `golang.org/x/term` is maintained by the Go team |
| The doctor check slows `doctor` down when Jira is unreachable | Low | 15-second client timeout; the check never blocks the result |

## Rollback Plan

Revert the change's commits. Nothing persisted by DeployDeck changes shape: the `jira:` section is optional and a config without it keeps loading. An entry already saved in the credential store stays there after a revert; remove it with `deploydeck jira logout` before reverting, or with the operating system's credential manager (service `deploydeck-jira`).

## Dependencies

- `github.com/zalando/go-keyring` v0.2.8.
- `golang.org/x/term` v0.48.0.
- An Atlassian classic API token per user, created at https://id.atlassian.com/manage-profile/security/api-tokens.

## Success Criteria

- [x] `deploydeck jira login` verifies a pasted token against Jira and stores it in the operating system's credential store; a rejected token or an invisible project stores nothing.
- [x] `deploydeck jira status` and `deploydeck doctor` say where the credentials come from and whether Jira accepts them; the doctor check never blocks.
- [x] No command path writes the token to stdout, stderr, an error, a file or a process argument list.
- [ ] Independent security verification and a real check against `acme.atlassian.net` (T3).
