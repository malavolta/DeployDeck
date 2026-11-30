# Tasks: Release Board

Strict TDD: every code task is RED (failing test first) then GREEN (minimal code). Test command: `go test ./...` (`-short` skips the tests that build a real git repository). Task ids `T1`-`T5` and spec ids `S1`-`S9` are those of `odd/tasks/release-board.md`.

## Phase 1: Configuration (T1; spec: "Release Configuration", "Window") — commit b961015

- [x] 1.1 RED: `internal/config/release_test.go`: default `environments` derived from `branches` (integration, other keys sorted, uat; empty values and duplicates dropped), default `branchPattern` and `candidateRequires`, the four validation texts, an omitted `release:` section still valid, and `ParseReleaseWindow` for `Nd`, `Nw`, `Nm`, `YYYY-MM-DD` and invalid values with a fixed clock.
- [x] 1.2 GREEN: create `internal/config/release.go` (`ReleaseConfig`, `ReleaseEnvironments`, `ReleaseBranchPattern`, `ReleaseCandidateRequires`, `ParseReleaseWindow`, `validateRelease`); add the `Release` field in `config.go`; call `validateRelease` from `validate.go`.
- [x] 1.3 `README.md`: document the `release:` block in the configuration sample.

## Phase 2: Git reads (T2; spec: "Facts From Merge Commits", "Base Check", "Board Output" fetch time) — commit 7d0dd0b

- [x] 2.1 RED: `internal/git/service_merges_test.go` with `exec.FakeRunner`: arguments and parsing of `FirstParentMerges` (with and without `--since`), `ReachableMerges`, `CherryLimited`, `RemoteBranchNames` (strips `origin/`, drops `HEAD` and other remotes) and `LastFetch`.
- [x] 2.2 RED: `internal/git/service_merges_integration_test.go` against a real temporary repository.
- [x] 2.3 GREEN: create `internal/git/service_merges.go` with the five read-only primitives. A repository that never fetched reports "no fetch", not an error.

## Phase 3: Engine (T3; spec: "Facts From Merge Commits", "Story States", "Window", "Base Check", "No-Ticket Rows") — commit 8d11c7f

- [x] 3.1 RED+GREEN: `subject_test.go` / `subject.go`: the three merge-subject forms and the ignored ones.
- [x] 3.2 RED+GREEN: `names_test.go` / `names.go`: ticket normalization (`otacupyr2371` -> `OTACUPYR-2371`) and the base-name examples (`x-UAT`, `x-INT2`, `x-UAT-V2`, `x-UAT-2`, `x-V2-UAT`, `x-INTEG`, `x`).
- [x] 3.3 RED+GREEN: `classify_test.go` / `classify.go`: one state per row, first match wins; which rows exist; `Branch` from the newest merge; rows sorted by key.
- [x] 3.4 RED+GREEN: `collect_test.go` / `collect.go` with a fake `GitReader`: missing branch error, explicit window, previous-release window, 60-day fallback, ignored sources.
- [x] 3.5 RED+GREEN: `compare_test.go` / `compare.go`: matches, differs with totals, missing base, git failure -> not comparable; state never changes.
- [x] 3.6 `integration_test.go`: collector, classifier and comparator against a real temporary repository.

## Phase 4: Command and renderers (T4; spec: "Release Status Command", "Board Output", "Ticket Detail Output")

Depends on 1, 2 and 3.

- [x] 4.1 RED: `cmd/deploydeck/release_render_test.go`: complete-output equality for the board (the spec sample byte for byte, `--all`, a release branch, each window-line variant, unknown fetch, each annotation, a no-ticket row in main, the empty board) and for the detail (the spec sample, a merge without PR, two merges in one environment, each state line, each base warning, no data). Run: fails to compile.
- [x] 4.2 RED: `cmd/deploydeck/release_test.go`: registration of `release status` and its flags; end-to-end through `newRootCmd(Deps{})` in a real temporary repository (board rows and summary, ticket detail, `--since`); `runReleaseStatus` with a fixed clock (complete output with `release.window`, `--since`, `--release`, `--all`); exact error texts for an invalid `--since`, no production branch, no environments, an invalid `release.window`, a branch missing on origin and an unknown ticket; no stdout on failure; refs and files identical before and after. Run: fails to compile.
- [x] 4.3 GREEN: create `cmd/deploydeck/release_render.go` (`renderReleaseBoard`, `renderReleaseDetail`) and `cmd/deploydeck/release.go` (`newReleaseCmd`, `newReleaseStatusCmd`, `runReleaseStatus`); register `newReleaseCmd()` in `cmd/deploydeck/main.go` next to `newRunsCmd()`.
- [x] 4.4 PRESERVE: the existing `TestRunsCmd_Registered` and `TestNewRootCmd_RegistersDoctorSubcommand` pass unchanged after the `main.go` edit.

## Phase 5: Documentation (no tests; verify by reading)

- [x] 5.1 `README.md`, "Release board": purpose, `TICKET`, the three flags, one sample of each output, read-only and no fetch, link to the `release:` block.
- [x] 5.2 `docs/HISTORIAS.md`: add HU-021 after HU-020, plus its rows in the implementation order, the estimate table and the e2e index.
- [x] 5.3 OpenSpec change `release-board`: proposal, design, tasks and the `release-board` spec delta.

## Phase 6: Verification (T5)

- [x] 6.1 `go test ./cmd/deploydeck/...`, `go test ./... -short`, `go vet ./...`, `gofmt -l cmd internal`, `go build ./...`.
- [ ] 6.2 Real-data check of the board against `giss-salesforce/salesforce`.

## Review Workload Forecast

| Area | Lines | Notes |
|---|---|---|
| Configuration (b961015) | 564 | 359 of them tests |
| Git reads (7d0dd0b) | 781 | 624 of them tests |
| Engine (8d11c7f) | 1889 | 1229 of them tests |
| Command and renderers | 1413 | 939 of them tests |
| Docs (README, HISTORIAS, OpenSpec) | ~640 | |

- Delivery: one branch, `feat/release-board`, with one commit per phase so each can be reviewed on its own.
- Review risk: low. The feature is read-only and additive: a new package, a new command and an optional configuration section. No existing flow, persisted schema or import boundary of `internal/app` changes.
- Review focus: the classifier rules (`internal/release/classify.go`), the automatic window (`collect.go`), and the byte-exact renderer output (`cmd/deploydeck/release_render.go`).
