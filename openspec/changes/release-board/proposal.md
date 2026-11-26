# Proposal: Release Board

## Intent

When the monthly release approaches, someone rebuilds by hand which stories went through INT and UAT and are still not in `main`, looking at pull requests one by one. With 50 to 60 active stories per cycle it is easy to forget one, or to ship one that was never validated. DeployDeck can promote a story to an environment, but it has no overall view of every story against the release.

This change adds that view as a read-only command, `deploydeck release status`. It is delivery 1 of `docs/PROPUESTA-RELEASE.md` and implements HU-021.

**Delivery phase:** Fase 5 Productizacion (operational tooling, documentation).

## Scope

### In Scope
- `deploydeck release status [TICKET] [--since <w>] [--release <branch>] [--all]`. It prints the board, or the detail block of one ticket.
- Facts read from merge-commit subjects of the remote-tracking refs (`origin/<branch>`):
  - first-parent merges of each environment branch, inside the window;
  - every merge reachable from production (whole history);
  - first-parent merges of `origin/<production>..origin/<branch>` when `--release` is given.
- One state per story: `SIN TICKET`, `EN MAIN`, `EN RELEASE`, `CANDIDATA`, `EN CURSO`.
- An optional `release:` section in `deploydeck.yaml`: `environments`, `branchPattern`, `candidateRequires`, `window`. An omitted section stays valid.
- The window: `--since`, else `release.window`, else since the previous release reached production (60 days when there is none).
- A base-versus-environment check for every candidate, through `git cherry`. It warns and never blocks.
- No-ticket branches listed apart, by base branch name.
- Docs:
  - a README section, "Release board";
  - HU-021 plus its e2e table row in `docs/HISTORIAS.md`.

### Out of Scope
- A TUI screen for the board.
- `gh` enrichment: open pull requests, approvals, reverts (delivery 2).
- Jira: token, task state, AI context, comments (deliveries 2b and 2c).
- Opening pull requests to the release branch and the `.deploydeck/release/` plan file (delivery 3).
- Detecting the open release branch automatically. It is the explicit `--release` flag.
- Fetching. The command reads the refs as they are.

## Capabilities

### New Capabilities
- `release-board`: the read-only board and ticket detail of `deploydeck release status`, the `release:` configuration, the window rules and the base check.

### Modified Capabilities
None

## Approach

A new package, `internal/release`, separates a collector (git facts), a pure classifier (rules) and a base comparator. `internal/git` gains four read-only primitives and `internal/config` gains the `release:` section. `cmd/deploydeck` adds the command and two pure text renderers. Splitting collector from classifier lets the rules be tested with invented facts and no repository.

INT and UAT never converge with `main`, so "is it in main" cannot be answered by following commits. Stories are matched by ticket, taken from the name of the merged source branch.

## Affected Areas

| Area | Impact | Description |
|------|--------|-------------|
| `internal/config/release.go`, `config.go`, `validate.go` | New / Modified | `release:` section, effective-value helpers, validation, window parser |
| `internal/git/service_merges.go` | New | Merge logs, limited cherry, origin branch names, last fetch time |
| `internal/release/` | New | Subject parser, ticket and base-name rules, classifier, collector, comparator |
| `cmd/deploydeck/release.go`, `release_render.go`, `main.go` | New / Modified | Command, renderers, registration on the root |
| `README.md`, `docs/HISTORIAS.md` | Modified | Documentation |

## Risks

| Risk | Likelihood | Mitigation |
|------|------------|------------|
| The board is read as current when the refs are stale | Med | The header prints the time of the last fetch; the README says the command does not fetch |
| A merged change was reverted later and still shows as merged | Med | Documented limit; `gh` enrichment is delivery 2 |
| "base ≠ UAT" has false positives, because a conflict resolved during a cherry-pick changes the patch | High | The check warns with counts and never changes the state |
| A story with several branches (`-V2`, partial PRs) shows as merged when only part of it is | Med | Documented limit: the board says the story touched the environment |
| The base branch is named differently from the `-UAT` branch without its suffix | Low | Shown as "sin rama base"; manual association belongs to the plan file of delivery 3 |
| A branch merged with no ticket in its name cannot be attributed to a story | Med | Listed apart under `SIN TICKET` |

## Rollback Plan

Revert the PR. The command writes nothing: no Git state, no files, no persisted schema, so there is nothing to undo in a repository where it ran. The `release:` configuration section is optional and only this command reads it.

## Dependencies

- `git` only. No `gh`, no Jira, no network.
- Existing `ticketPatterns` and `branches` configuration.

## Success Criteria

- [x] `deploydeck release status` prints the board in the exact layout of the spec and exits 0.
- [x] `deploydeck release status TICKET` prints the block of that story in the format the user asked for.
- [x] Every documented error exits 1, is prefixed `release status: ` and prints no board.
- [x] The command leaves refs and working tree untouched and never fetches.
- [ ] The board matches a manual check against the real repository (`acme-salesforce/salesforce`).
