# Design: Release Board

## Technical Approach

`deploydeck release status` composes three steps from `internal/release` and prints the result. `Collect` reads merge commits from the remote-tracking refs and resolves the window. `Classify` is pure: it groups the merges into stories by ticket and gives each story one state. `CompareBases` runs `git cherry` for the candidates only. The command (`cmd/deploydeck/release.go`) derives the options from the configuration and the flags, and two pure renderers (`release_render.go`) turn a `release.Board` into text. Nothing writes to the repository, and nothing fetches.

## Verified Facts

| Fact | Evidence |
|---|---|
| INT and UAT never converge with `main` (1370 and 902 commits apart), so presence in `main` must be matched by ticket | `docs/PROPUESTA-RELEASE.md`, "Cómo funciona el repositorio hoy" |
| The base branch goes to the release, not the `-UAT` branch | `docs/PROPUESTA-RELEASE.md`, "La regla: a la release va la rama base" |
| Branch prefixes are inconsistent (`UserSTORY/`, `UserStor/`, `Feaure/`); the ticket is the only reliable key | `docs/PROPUESTA-RELEASE.md` |
| Remote branch names differ in case from merge subjects, so the base lookup is case-insensitive | `internal/release/compare.go` (`remoteBranch`) |
| `git log --since` filters on committer date, while `Commit.Date` is the author date | `internal/git/service_merges.go` (`FirstParentMerges`) |
| A repository that never fetched has no `FETCH_HEAD`: that is "unknown", not an error | `internal/git/service_merges.go` (`LastFetch`) |
| `config.Load` applies no default for `release:`; effective values are derived on demand | `internal/config/release.go` |

## Architecture Decisions

| Decision | Options | Tradeoff | Choice |
|---|---|---|---|
| Source of facts | (a) merge-commit subjects from git; (b) `gh` pull-request API | (b) needs network and GitHub Enterprise access and was not verified against the real host. (a) works offline but cannot see reverts or open PRs. | **(a)**. `gh` enrichment is a later delivery. |
| Key of a story | Ticket from the source branch name, or commit ancestry | Ancestry fails because the environment branches never converge with production. | Ticket, normalized (upper case, dash inserted). |
| Production facts | First-parent merges, or every reachable merge | First-parent would miss the stories that entered through a release branch. | Every reachable merge, whole history. |
| Automatic window | Since the last release, or since the previous one | Since the last release hides the stories merged to UAT before it that did not make it (about half of the candidates in the real repository). | Since the previous release; 60 days when there is none. |
| Candidate rule | Fixed (UAT), or configurable | Projects have different environment sets (`UAT`, `UAT2`). | `release.candidateRequires`, any of the listed branches; default `[branches.uat]`. |
| Base check outcome | Block, or warn | The comparison is by patch content and has false positives after a resolved conflict. | Warn with counts; never change the state, never fail the command. |
| Release branch | Auto-detect, or explicit flag | Auto-detection needs a naming rule the project has not fixed. | Explicit `--release <branch>`. |
| Where rendering lives | In `internal/release`, or in the command | The engine stays free of presentation and language. | Two pure functions in `cmd/deploydeck/release_render.go`. |
| Config validation in the command | Run the full `Config.Validate`, or check only what the board needs | Full validation would make the board fail on unrelated keys; no other command runs it outside `doctor`. | Check production, environments and the window in the command, with the same texts. |

## Data Flow

```
RunE ── os.Getwd, flags ──> runReleaseStatus(w, dir, args, now)
  resolveRoots(raw cwd) ──> gitRoot, cfg
  cfg + flags ──> release.Options            (errors: production, environments, --since)
  release.Collect(gitRoot)  ──> Facts        (errors: branch origin/<b> not found)
     RemoteBranchNames
     window: explicit | previous release | 60 days
     FirstParentMerges(origin/<env>, since)   per environment
     ReachableMerges(origin/<production>)
     FirstParentMerges(origin/<production>..origin/<release>)   with --release
  release.Classify(Facts) ──> Board          (pure)
  release.CompareBases(&Board)               (git cherry, candidates only, never fails)
  TICKET ? renderReleaseDetail(Board, ticket) : LastFetch + renderReleaseBoard(view)
```

Nothing is written to stdout until every step succeeded, so a failing command prints no board.

## States

First match wins:

1. `SIN TICKET`: the source branch has no ticket. Keyed by base branch name.
2. `EN MAIN`: the ticket is a source ticket of a merge reachable from production.
3. `EN RELEASE`: `--release` was given and the ticket is in the release range.
4. `CANDIDATA`: merged, within the window, into at least one `candidateRequires` branch.
5. `EN CURSO`: merged into some environment, none of them required.

## Base Name And Base Check

The base name of a source branch is the source with a trailing environment suffix removed. The suffix regex is built from the environment names without their trailing digits, case-insensitive: `[-_](INT|INTEG|UAT)[0-9]*([-_]?v?[0-9]+)*$`. For each merge `M` of a candidate into a required branch, the comparator runs `git cherry origin/<base> M^2 M^1`; `+` lines are commits with no equivalent in the base.

| Result | Row annotation |
|---|---|
| No merge has a base branch on the remote | `⚠ sin rama base` |
| Any `+` line | `⚠ base ≠ UAT (N de M commits sin equivalente)` |
| A git failure on one comparison | `⚠ base no comparable` |
| Every commit has an equivalent | none |

## Rendering

- Board: the `HISTORIA` column is as wide as the longest key of its own section (or the header word); each `✔`/`·` column is as wide as its name; columns are separated by two spaces; `RAMA` is last and unpadded; no line has trailing spaces. Widths count runes.
- Detail: the label column is as wide as the longest label printed; the PR column is as wide as the widest PR of the block; an environment with several merges prints one line per merge.
- Dates print as `2006-01-02` and the fetch time as `2006-01-02 15:04`, both in local time.

## File Changes

| File | Action | Description |
|---|---|---|
| `internal/config/release.go` | Create | `ReleaseConfig`, `ReleaseEnvironments`, `ReleaseBranchPattern`, `ReleaseCandidateRequires`, `ParseReleaseWindow`, `validateRelease` |
| `internal/config/config.go`, `validate.go` | Modify | `Release` field; call `validateRelease` |
| `internal/git/service_merges.go` | Create | `FirstParentMerges`, `ReachableMerges`, `CherryLimited`, `RemoteBranchNames`, `LastFetch` |
| `internal/release/types.go` | Create | `GitReader`, `Options`, `Merge`, `Window`, `Facts`, `State`, `BaseCheck`, `Story`, `Board` |
| `internal/release/subject.go`, `names.go` | Create | Merge-subject parser; ticket and base-name rules |
| `internal/release/collect.go`, `classify.go`, `compare.go` | Create | Collector, pure classifier, base comparator |
| `cmd/deploydeck/release.go` | Create | `newReleaseCmd`, `newReleaseStatusCmd`, `runReleaseStatus` |
| `cmd/deploydeck/release_render.go` | Create | `renderReleaseBoard`, `renderReleaseDetail` |
| `cmd/deploydeck/main.go` | Modify | Register `newReleaseCmd()` on the root |
| `README.md` | Modify | `release:` config block; "Release board" section |
| `docs/HISTORIAS.md` | Modify | HU-021 after HU-020; order, estimate and e2e index rows |

Boundary: `internal/release` imports only `internal/git` (for `git.Commit`) and the standard library. It loads no configuration and renders nothing. `internal/app` is untouched.

## Testing Strategy (Strict TDD)

| Layer | What | Approach |
|---|---|---|
| Unit | `release:` config | Defaults, validation texts, window parser with a fixed clock |
| Unit | git primitives | `exec.FakeRunner` for arguments and parsing |
| Integration | git primitives, engine | Real temporary repository, skipped under `-short` |
| Unit | Subject parser, ticket and base names | Table cases from the spec examples |
| Unit | Classifier | Invented facts, no repository |
| Unit | Collector, comparator | Fake `GitReader` |
| Unit | Renderers | Hand-built `release.Board`, complete output compared for equality, including the spec samples byte for byte |
| E2E | Command | `newRootCmd(Deps{})` and `runReleaseStatus` in a real temporary repository whose `origin/*` refs are published with `git update-ref`; exact error texts; refs and files compared before and after |

## Threat Matrix

All rows are N/A. The command adds read-only git subprocesses (merge logs, `git cherry`, the remote branch listing and `git rev-parse`) through the existing `internal/exec` runner. It performs no fetch, push, commit, branch creation or PR automation, writes no file and handles no credential.

## Known Limits

- The state comes from the name of the merged branch. A branch with no ticket cannot be attributed to a story.
- A merged pull request does not guarantee the change is still there: a later revert still shows as merged.
- With several branches per story, the board says the story touched the environment, not that all of it is there.
- "base ≠ UAT" has false positives.
- Locating the base branch depends on its name.

## Migration / Rollout

No migration is required. The `release:` section is optional and every existing configuration keeps loading and validating unchanged.

## Open Questions

None blocking. Deliveries 2, 2b, 2c and 3 of `docs/PROPUESTA-RELEASE.md` are separate changes.
