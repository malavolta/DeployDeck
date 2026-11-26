# Proposal: Jira Status

## Intent

The release board (`deploydeck release status`, HU-021) says what git knows about each story. The team also tracks each story in Jira, and the two drift apart: a story merged into UAT that Jira still shows in progress, a story Jira calls done that never reached production. The request, verbatim: "el jira lo usaremos para 2 cosas, uno verificar el estado de la tarea en jira". The board shows the Jira status of each story next to what git says, flags the disagreements, and shows the next release from Jira.

This is the first time DeployDeck uses the stored Jira credential for anything other than checking it, and the first time it sends a request built from repository data.

**Delivery phase:** Fase 5 Productizacion. HU-023, delivery 2b of `docs/PROPUESTA-RELEASE.md`. Builds on `jira-auth` (HU-022) and `release-board` (HU-021).

## Scope

### In Scope
- Three optional keys under `jira:` in `deploydeck.yaml`: `readyStatuses`, `doneStatuses`, `releaseVersionPattern`.
- Two read-only calls in the hardened Jira client: issue search (`/rest/api/3/search/jql`, batched and paginated) and project versions (`/rest/api/3/project/<key>/versions`), plus the next-release selection.
- `deploydeck release status`: Jira wiring, a `--no-jira` flag, one header line, a `JIRA` column, disagreement warnings, and the Jira lines of the ticket detail.
- Docs: README ("Release board", the config block, "Jira") and HU-023 in `docs/HISTORIAS.md`.

### Out of Scope
- Writing to Jira (transitions, comments, fix versions).
- Showing Jira data in the TUI.
- Jira Server / Data Center, OAuth.
- Choosing the release branch from the Jira version (`--release` stays explicit).
- Caching Jira answers between runs.

## Capabilities

### New Capabilities
- `jira-status`: the Jira configuration keys for statuses and release versions, the issue and version reads, the next-release selection, and the Jira part of the release board and of the ticket detail.

### Modified Capabilities
- `release-board`: the board and the detail gain Jira output only when Jira takes part. When it does not (not configured, or `--no-jira`), every requirement of `release-board` holds unchanged and the output is byte-identical.

## Approach

- `internal/jira` gains `Issues`, `Versions` and `PickNextRelease`. The JQL is built inside the client from a project key of the validated shape and from integers; no caller-formatted key reaches it.
- `cmd/deploydeck/release_jira.go` is the only new composition: it resolves credentials, checks identity, asks for the issues of the rows the board prints and for the versions, and returns plain values. Every failure becomes the reason of one header line.
- `cmd/deploydeck/release_render.go` stays pure: it receives those values in the view and never sees a client. It removes control characters from every Jira string at print time.
- `release status` gets its collaborators through `Deps.Jira`, exactly as the `jira` commands do, so a command tree built without them cannot reach the keychain or the network.

## Affected Areas

| Area | Impact | Description |
|------|--------|-------------|
| `internal/config/jira.go` | Modified | `ReadyStatuses`, `DoneStatuses`, `ReleaseVersionPattern`, their validation, `EffectiveReleaseVersionPattern()` |
| `internal/jira/search.go` | New | `Issues`, `Versions`, `PickNextRelease` |
| `cmd/deploydeck/release_jira.go` | New | `fetchReleaseJira`, `releaseJiraNumber` |
| `cmd/deploydeck/release.go` | Modified | `--no-jira`, jira-section validation, the Jira step after the git board |
| `cmd/deploydeck/release_render.go` | Modified | `releaseJiraView`, header line, `JIRA` column, warnings, detail lines |
| `cmd/deploydeck/main.go` | Modified | `newReleaseCmd(deps)` |
| `README.md`, `docs/HISTORIAS.md` | Modified | Documentation |

## Risks

| Risk | Likelihood | Mitigation |
|------|------------|------------|
| A branch name reshapes the JQL | Med | Only tickets matching `^<project>-[0-9]+$` are used, and only their number travels; the client rebuilds the key |
| Jira text forges board lines or terminal sequences | Med | Control characters are removed from every Jira string before printing |
| The token leaks through the new output | Med | The existing redactor on every error and remote string; a leak assertion on every command test |
| A Jira outage breaks a command that worked without Jira | Med | Every Jira failure is one header line; exit code 0; the board is the one without Jira |
| The output of an existing command changes for users without Jira | Low | Jira takes part only with `jira.server` and `jira.project`; the existing tests pass unchanged; a differential check against the previous binary |
| Rejected credentials look like "no issues" | Med | Identity is checked with `/myself` before any search |

## Rollback Plan

Revert the change's commits. Nothing is persisted and nothing changes shape: the three keys are optional, and a `deploydeck.yaml` that sets them keeps loading on an older binary, which ignores keys it does not know. `--no-jira` is the immediate switch-off without a revert.

## Dependencies

- `jira-auth` (HU-022): credential resolution, the hardened client, `Deps.Jira`.
- `release-board` (HU-021): the board and the detail this change extends.
- No new Go module.

## Success Criteria

- [x] With Jira configured and valid credentials, the board shows the Jira header line, the `JIRA` column and the disagreement warnings; the detail shows the summary, the `JIRA` line and the warning.
- [x] Without Jira, or with `--no-jira`, the output is byte-identical to the previous binary's and nothing is read from the credential store or sent.
- [x] No Jira failure changes the exit code or the rows of the board.
- [x] No command path writes the token to stdout, stderr or an error.
- [ ] Independent verification and a real check against `acme.atlassian.net` (T3).
