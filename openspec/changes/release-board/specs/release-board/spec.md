# Delta for Release Board

Implements HU-021 (`docs/HISTORIAS.md`), delivery 1 of `docs/PROPUESTA-RELEASE.md`.

## ADDED Requirements

### Requirement: Release Status Command

`deploydeck release status [TICKET] [--since <w>] [--release <branch>] [--all]` SHALL print the release board to stdout and exit 0. The command SHALL be read-only: it SHALL NOT fetch, SHALL NOT write to the repository and SHALL NOT create files. Every git read SHALL use remote-tracking refs (`origin/<branch>`). Board text SHALL be Spanish. Errors SHALL be English, prefixed `release status: `, and SHALL exit 1 without printing a board.

#### Scenario: Board is printed
- GIVEN a repository whose `origin/<environment>` and `origin/<production>` refs exist
- WHEN `deploydeck release status` runs
- THEN the board is written to stdout and the exit code is 0

#### Scenario: Nothing is written or fetched
- GIVEN a repository that never fetched
- WHEN `deploydeck release status` runs
- THEN every ref and the working tree are unchanged
- AND no `FETCH_HEAD` exists afterwards

#### Scenario: A failure prints no board
- GIVEN an environment branch that does not exist on origin
- WHEN `deploydeck release status` runs
- THEN it fails with `release status: branch origin/<b> not found` and exit code 1
- AND nothing is written to stdout

### Requirement: Facts From Merge Commits

A story's presence in a branch SHALL be read from merge-commit subjects. `Merge pull request #<N> from <owner>/<branch>` SHALL yield PR `<N>` and source `<branch>` (the text after the first `/`). `Merge branch '<branch>' into <x>`, `Merge branch '<branch>' of <url> into <x>` and `Merge remote-tracking branch 'origin/<branch>'…` SHALL yield source `<branch>` and no PR. Any other subject SHALL be ignored. A merge SHALL be ignored when its source is the production branch, an environment branch, or matches `release.branchPattern`.

Environment facts SHALL come from the first-parent merges of each `origin/<env>`, limited to the window. Production facts SHALL come from every merge reachable from `origin/<production>` (whole history, not first-parent).

The ticket of a source branch SHALL be the first match of any `ticketPatterns` entry, matched case-insensitively, upper-cased, with a dash inserted when it is `LETTERS` followed by `DIGITS`.

#### Scenario: Pull-request merge carries the PR number
- GIVEN the subject `Merge pull request #926 from acme/refactor/PROYECTO-2371-INT` on `origin/INT`
- WHEN the facts are collected
- THEN the story `PROYECTO-2371` has a merge in `INT` with PR 926 and source `refactor/PROYECTO-2371-INT`

#### Scenario: Ticket is normalized
- GIVEN a source branch `feature/proyecto2371`
- WHEN its ticket is read
- THEN the ticket is `PROYECTO-2371`

#### Scenario: Story that entered through a release branch is in production
- GIVEN a story merged into a release branch that was later merged into production
- WHEN the facts are collected
- THEN the story counts as merged into production

#### Scenario: Environment back-merges are not stories
- GIVEN a merge into `origin/INT` whose source is `Release/Octubre2026`, `UAT` or the production branch
- WHEN the facts are collected
- THEN that merge is ignored

### Requirement: Story States

Each row SHALL have exactly one state, the first that matches: `SIN TICKET` (the source branch has no ticket); `EN MAIN` (the ticket is a source ticket of a merge reachable from production); `EN RELEASE` (`--release <branch>` was given and the ticket is a source ticket of a first-parent merge in `origin/<production>..origin/<branch>`); `CANDIDATA` (merged, within the window, into at least one branch of `candidateRequires`); `EN CURSO` (merged into some environment, none of them required).

A row SHALL exist for every ticket, or no-ticket key, with at least one environment merge dated inside the window, or at least one production-reachable merge dated inside the window, plus every ticket found in the `--release` branch.

#### Scenario: Candidate
- GIVEN a ticket merged into `UAT` inside the window, `candidateRequires: [UAT, UAT2]`, and no production merge
- WHEN the board is classified
- THEN the ticket is `CANDIDATA`

#### Scenario: In progress records what is missing
- GIVEN a ticket merged only into `INT`, with `candidateRequires: [UAT, UAT2]`
- WHEN the board is classified
- THEN the ticket is `EN CURSO` and its row ends with `falta UAT o UAT2`

#### Scenario: Production wins over the environments
- GIVEN a ticket merged into `UAT` and reachable from production
- WHEN the board is classified
- THEN the ticket is `EN MAIN`

#### Scenario: Release branch
- GIVEN `--release Release/Diciembre2026` and a ticket merged into that branch and not into production
- WHEN the board is classified
- THEN the ticket is `EN RELEASE`

### Requirement: Release Configuration

`deploydeck.yaml` SHALL accept an optional `release:` section with `environments` (column order), `branchPattern` (glob, default `Release/*`), `candidateRequires` (default `[branches.uat]`) and `window`. The default `environments` SHALL be `branches.integration`, then every other `branches` key except `integration`, `uat` and `production` sorted by key, then `branches.uat`, with empty values and duplicates dropped. An entirely omitted section SHALL stay valid, and every existing configuration SHALL keep loading and validating unchanged.

Validation SHALL fail with exactly: `config: release.environments has an empty entry`; `config: release.branchPattern %q is not a valid glob`; `config: release.window %q is invalid (use Nd, Nw, Nm or YYYY-MM-DD)`; `config: release.candidateRequires entry %q is not in release.environments` (checked against the effective environments, only when `candidateRequires` is set).

The command SHALL fail with `release status: branches.production is not configured` when there is no production branch, with `release status: no environment branches configured` when the effective environment list is empty, and with `release status: branch origin/<b> not found` when an environment or production ref does not exist.

#### Scenario: Omitted section uses the defaults
- GIVEN `branches: {integration: INT, uat: UAT, production: main}` and no `release:` section
- WHEN the board is built
- THEN the columns are `INT`, `UAT` and the candidate rule is `[UAT]`

#### Scenario: Candidate entry outside the environments is rejected
- GIVEN `release.environments: [INT, UAT]` and `release.candidateRequires: [UAT2]`
- WHEN the configuration is validated
- THEN it fails with `config: release.candidateRequires entry "UAT2" is not in release.environments`

#### Scenario: No production branch
- GIVEN a configuration without `branches.production`
- WHEN `deploydeck release status` runs
- THEN it fails with `release status: branches.production is not configured`

### Requirement: Window

`--since` SHALL win over `release.window`. Both SHALL accept `Nd`, `Nw`, `Nm` (N >= 1; days, weeks, calendar months before now) or a `YYYY-MM-DD` date. An invalid `--since` SHALL fail with `release status: invalid --since %q (use Nd, Nw, Nm or YYYY-MM-DD)`. With neither set, the window SHALL start at the date of the newest first-parent merge into production of the previous release branch: walking production's first-parent merges newest first and taking the sources that match `release.branchPattern`, the first distinct source name is the last release and the next different name is the previous one. When there is no previous release, the window SHALL be 60 days. The header SHALL state where the window came from.

#### Scenario: --since wins over the configuration
- GIVEN `release.window: 6w` and `--since 2026-11-25`
- WHEN the board is printed
- THEN the window line is `Ventana: desde 2026-11-25 (--since 2026-11-25)`

#### Scenario: Configured window
- GIVEN `release.window: 6w`, no `--since`, and today 2026-11-26
- WHEN the board is printed
- THEN the window line is `Ventana: desde 2026-10-15 (release.window 6w)`

#### Scenario: Automatic window starts at the previous release
- GIVEN production merged `Release/Octubre2026` on 2026-10-23 and later `Release/Noviembre2026`
- WHEN the board is printed with no `--since` and no `release.window`
- THEN the window line is `Ventana: desde 2026-10-23 (release anterior: Release/Octubre2026)`

#### Scenario: No previous release
- GIVEN production has merged at most one release branch
- WHEN the board is printed with no `--since` and no `release.window`
- THEN the window starts 60 days ago and the line ends with `(sin release anterior: 60 días)`

#### Scenario: Invalid --since
- GIVEN `--since 0d`
- WHEN the command runs
- THEN it fails with `release status: invalid --since "0d" (use Nd, Nw, Nm or YYYY-MM-DD)`

### Requirement: Base Check

The base name of a source branch SHALL be the source with a trailing environment suffix removed, using the case-insensitive regex built from the environment names without their trailing digits: `[-_](INT|INTEG|UAT)[0-9]*([-_]?v?[0-9]+)*$`. For every `CANDIDATA` row, each of its merges into a `candidateRequires` branch inside the window SHALL be compared with its base: the base branch is the remote branch whose name equals the base name case-insensitively, and with merge commit `M` the comparison is `git cherry origin/<base> M^2 M^1`, where `+` lines are commits with no equivalent in the base. A row none of whose merges has a base branch SHALL be marked `sin rama base`. Otherwise totals SHALL be summed over the merges that have one, and any `+` SHALL mark the row `base ≠ UAT`. A git failure on one comparison SHALL mark the row `base no comparable` and SHALL NOT fail the command. The check SHALL never change the state.

A promotion branch is a source branch that matches the configured `branchFormat` (for example `deploy/DEMO-2-to-UAT`). Its base name SHALL NOT be derived with the suffix rule: a promotion branch SHALL be left unchanged. Its base branch SHALL be looked up by ticket: the remote branches whose ticket equals the source's ticket and that are not promotion branches, that the suffix rule leaves unchanged, that do not match `release.branchPattern`, and that are neither an environment nor the production branch. Exactly one such branch SHALL be the base branch of that merge. None SHALL mean the merge has no base branch. More than one SHALL mark the row `base no comparable`.

#### Scenario: Base name examples
- GIVEN the environments `INT`, `INTEG`, `UAT`
- WHEN the base names of `x-UAT`, `x-INT2`, `x-UAT-V2`, `x-UAT-2`, `x-V2-UAT`, `x-INTEG` and `x` are computed
- THEN they are `x`, `x`, `x`, `x`, `x-V2`, `x` and `x`

#### Scenario: Base lacks commits validated in UAT
- GIVEN a candidate whose `-UAT` merge carries 6 commits, 5 of them with no equivalent in the base branch
- WHEN the board is printed
- THEN its row ends with `⚠ base ≠ UAT (5 de 6 commits sin equivalente)` and the row stays in `CANDIDATAS`

#### Scenario: No base branch on the remote
- GIVEN a candidate whose base name matches no remote branch
- WHEN the board is printed
- THEN its row ends with `⚠ sin rama base`

#### Scenario: Comparison failure does not fail the command
- GIVEN `git cherry` fails for one candidate
- WHEN the board is printed
- THEN that row ends with `⚠ base no comparable` and the command exits 0

#### Scenario: Promotion branch is compared with the base branch of its ticket
- GIVEN the default `branchFormat`, a candidate `DEMO-2` merged through `deploy/DEMO-2-to-INT` and `deploy/DEMO-2-to-UAT`, and the remote branches `DEMO-2-mi-cambio`, `deploy/DEMO-2-to-INT`, `deploy/DEMO-2-to-UAT`, `INT`, `UAT` and `main`
- WHEN the board is printed
- THEN the `RAMA` of the row is `DEMO-2-mi-cambio`
- AND the comparison is `git cherry origin/DEMO-2-mi-cambio M^2 M^1`
- AND with every commit equivalent the row carries no warning

#### Scenario: Promotion branch with no base branch
- GIVEN a candidate merged through `deploy/DEMO-2-to-UAT` and no other remote branch of `DEMO-2` without an environment suffix
- WHEN the board is printed
- THEN the `RAMA` of the row is `deploy/DEMO-2-to-UAT` and the row ends with `⚠ sin rama base`

#### Scenario: Promotion branch with several possible base branches
- GIVEN a candidate merged through `deploy/DEMO-2-to-UAT` and the remote branches `DEMO-2-a` and `DEMO-2-b`
- WHEN the board is printed
- THEN the `RAMA` of the row is `deploy/DEMO-2-to-UAT` and the row ends with `⚠ base no comparable`
- AND no `git cherry` runs for that row

### Requirement: No-Ticket Rows

A source branch with no ticket SHALL be shown apart, under `SIN TICKET`, keyed by its base branch name. Such a row SHALL show `MAIN` as merged when a production-reachable merge has the same base name, compared case-insensitively.

#### Scenario: No-ticket branch is listed by name
- GIVEN `feature/AREA_Agente_VirtualV6` merged into `INT` and `UAT` inside the window
- WHEN the board is printed
- THEN it is a row of `SIN TICKET` keyed `feature/AREA_Agente_VirtualV6`

#### Scenario: No-ticket branch already in production
- GIVEN `hotfix/20261104` merged into `UAT` and reachable from production
- WHEN the board is printed
- THEN its `SIN TICKET` row shows `✔` under `MAIN`

### Requirement: Board Output

The board SHALL print the header (`Tablero de release`, the window line, `Último fetch:`, and `Rama de release: <branch>` only with `--release`), a blank line, the sections, and the summary line. Columns SHALL be the environments, then `RELEASE` only when `--release` is given, then `MAIN`, with `✔` for merged and `·` for not. Sections SHALL appear in the order `CANDIDATAS`, `EN CURSO`, `EN RELEASE`, `SIN TICKET`, `EN MAIN`; empty sections SHALL be omitted; rows SHALL be sorted by key. `EN MAIN` SHALL collapse to `EN MAIN (<n>) — usar --all para listarlas` unless `--all` is given. `RAMA` SHALL be the base name of the row's most recent merge source; when that source is a promotion branch (see "Base Check"), `RAMA` SHALL be its unique base branch in the remote's own spelling, or the source branch unchanged when there is none or several. `Último fetch:` SHALL be the modification time of `FETCH_HEAD` as `2006-01-02 15:04` in local time, or `desconocido`. With no rows at all, the board SHALL print, after the header, the single line `No hay historias en la ventana.` and no summary.

The layout SHALL be exactly:

```
Tablero de release
Ventana: desde 2026-10-23 (release anterior: Release/Octubre2026)
Último fetch: 2026-11-26 12:55

CANDIDATAS (2)
  HISTORIA       INT  INTEG  UAT  MAIN  RAMA
  PROYECTO-2354  ✔    ·      ✔    ·     UserStory/PROYECTO-2354-V2  ⚠ base ≠ UAT (5 de 6 commits sin equivalente)
  PROYECTO-2371  ✔    ·      ✔    ·     refactor/PROYECTO-2371

EN CURSO (1)
  HISTORIA       INT  INTEG  UAT  MAIN  RAMA
  PROYECTO-2138  ✔    ·      ·    ·     UserStory/PROYECTO-2138  falta UAT

SIN TICKET (1)
  HISTORIA                       INT  INTEG  UAT  MAIN  RAMA
  feature/AREA_Agente_VirtualV6  ✔    ·      ✔    ·     feature/AREA_Agente_VirtualV6

EN MAIN (39) — usar --all para listarlas

Resumen: 2 candidatas · 1 en curso · 0 en release · 1 sin ticket · 39 en main
```

#### Scenario: Default board
- GIVEN 2 candidates, 1 story in progress, 1 no-ticket branch and 39 stories in production
- WHEN `deploydeck release status` runs
- THEN the output is the layout above, with `EN MAIN` collapsed to one line

#### Scenario: --all lists the stories in production
- GIVEN stories in production inside the window
- WHEN `deploydeck release status --all` runs
- THEN `EN MAIN (<n>)` is rendered as a section with its own header and rows

#### Scenario: --release adds the column and the header line
- GIVEN `--release Release/Diciembre2026`
- WHEN the board is printed
- THEN the header carries `Rama de release: Release/Diciembre2026`
- AND every section has a `RELEASE` column between the environments and `MAIN`

#### Scenario: Repository that never fetched
- GIVEN a repository with no `FETCH_HEAD`
- WHEN the board is printed
- THEN the header carries `Último fetch: desconocido`

#### Scenario: Empty board
- GIVEN no story has a merge inside the window
- WHEN the board is printed
- THEN after the header the only line is `No hay historias en la ventana.` and there is no summary

### Requirement: Ticket Detail Output

With a `TICKET` argument, normalized like a source-branch ticket, the command SHALL print one block: the ticket, one line per environment in column order with every merge of that environment inside the window newest first, the `MAIN` line, and the state line. A merge without PR SHALL print `-` in the PR column. `MAIN` SHALL print `MERGEADO` or `NO ESTÁ`. The state line SHALL be one of `CANDIDATA A RELEASE — NO ESTÁ EN MAIN`, `EN CURSO — falta <A> o <B>`, `EN RELEASE — <branch>`, `EN MAIN`. A candidate with a base warning SHALL add a last line with the same annotation text as the board. A ticket with no row SHALL fail with `release status: no data for <TICKET> in the window`.

The layout SHALL be exactly:

```
PROYECTO-2371
   INT    MERGEADO  #926  2026-11-23  refactor/PROYECTO-2371-INT
   INTEG  —
   UAT    MERGEADO  #927  2026-11-23  refactor/PROYECTO-2371-UAT
   MAIN   NO ESTÁ
CANDIDATA A RELEASE — NO ESTÁ EN MAIN
```

#### Scenario: Candidate detail
- GIVEN `PROYECTO-2371` merged into `INT` (PR 926) and `UAT` (PR 927) on 2026-11-23 and not in production
- WHEN `deploydeck release status proyecto2371` runs
- THEN the output is the layout above

#### Scenario: Merge without PR
- GIVEN a merge made with `git merge`, with no PR number
- WHEN its detail line is printed
- THEN the PR column shows `-`

#### Scenario: Candidate with a base warning
- GIVEN a candidate whose base check found 5 of 6 commits with no equivalent
- WHEN its detail is printed
- THEN the last line is `⚠ base ≠ UAT (5 de 6 commits sin equivalente)`

#### Scenario: Unknown ticket
- GIVEN no row for `PROJ-999` in the window
- WHEN `deploydeck release status proj-999` runs
- THEN it fails with `release status: no data for PROJ-999 in the window` and prints nothing to stdout
