# DeployDeck

A terminal UI that promotes Salesforce commits between environments through
controlled Git cherry-picks. It wraps `git`, `sf`, `sfdx-git-delta` and `gh`, so
you run the whole promotion — discover commits → branch → cherry-pick → delta →
CheckOnly validation → PR → deploy — from one screen instead of scripting it by
hand. Nothing runs through a shell.

Built with [Bubble Tea](https://github.com/charmbracelet/bubbletea), Bubbles,
[Lip Gloss](https://github.com/charmbracelet/lipgloss) and
[Cobra](https://github.com/spf13/cobra).

## The flow

Each step is its own screen. After you confirm the plan, DeployDeck goes
through the screens up to the PR on its own and stops only where something
needs you (see [Automatic promotion](#automatic-promotion)):

1. **Doctor** — checks `git`, `sf`, `sfdx-git-delta`, `code-analyzer`, `gh`.
2. **Select** — suggests the ticket from your branch, discovers the commits in
   range, you pick which ones and the target environment.
3. **Branch** — creates `deploy/<ticket>-to-<target>`, or reuses an existing one
   and appends only the new commits.
4. **Cherry-pick** — interactive conflict resolution, then post-pick verification.
5. **Delta** — builds the package with `sfdx-git-delta`.
6. **Code Analyzer** — runs `sf code-analyzer run` differentially (target vs. `HEAD`) and blocks advancing if new violations appear.
7. **Profile Guard** — checks changed `*.profile-meta.xml` files for `objectPermissions`, `fieldPermissions`, and `classAccesses` changes (warning-only; you can press `Enter` to continue).
8. **Validate** — CheckOnly against the org, with real failure detail: component
   `file:line`, test stack traces, per-class coverage below the gate.
9. **PR** — pushes and opens the PR (optional AI title/description + a verifiable
   signature).
10. **Deploy** — promotes the validated job, optionally behind a per-environment
    approval gate.

## Requirements

| Tool | For | macOS | Linux |
|------|-----|-------|-------|
| **git** ≥ 2 | cherry-picks | `brew install git` | `apt install git` / `dnf install git` |
| **Salesforce CLI (`sf`)** ≥ 2 | validate / deploy | `brew install sf` | `npm i -g @salesforce/cli` |
| **sfdx-git-delta** ≥ 5 | delta package | `sf plugins install sfdx-git-delta` | same |
| **Salesforce Code Analyzer (`code-analyzer`)** | differential static analysis (required unless `codeAnalyzer.enabled: false`) | `sf plugins install code-analyzer` | same |
| **GitHub CLI (`gh`)** | PRs, reviews | `brew install gh` | [cli.github.com](https://cli.github.com/manual/installation) |

Then authenticate what you use — `sf org login web --alias <ALIAS>` per org,
`gh auth login` — and run `deploydeck doctor` to see what's still missing.

## Install

```sh
brew install malavolta/tap/deploydeck                              # macOS (cask)
go install github.com/malavolta/DeployDeck/cmd/deploydeck@latest   # Linux / any OS (Go 1.26)
```

Windows: `scoop bucket add deploydeck https://github.com/malavolta/scoop-bucket && scoop install deploydeck`.
See the [Windows installation and first-run guide](docs/GUIA-WINDOWS.md) for a
complete setup, including Salesforce and GitHub Enterprise authentication. Or
grab a prebuilt binary from [Releases](https://github.com/malavolta/DeployDeck/releases).
On Linux the Homebrew cask is unavailable — use `go install` or the tarball.

## Update

```sh
brew upgrade --cask deploydeck                                     # macOS
scoop update deploydeck                                            # Windows
go install github.com/malavolta/DeployDeck/cmd/deploydeck@latest   # Linux / any OS
```

DeployDeck is a **cask**, not a formula — `brew upgrade deploydeck` (without
`--cask`) will not find it.

When a newer release exists, the main menu shows a banner; press `u` there to
quit and run the matching command (Windows prints it instead, since the running
`.exe` is locked). The check is cached for 24 hours; set
`DEPLOYDECK_NO_UPDATE_CHECK=1` to disable it.

## Configure

Put `deploydeck.yaml` at your Salesforce project root (next to
`sfdx-project.json`) and run `deploydeck` there — it resolves the git root, the
SFDX project root and the `.deploydeck/` artifacts root separately, so the
project can sit in a subdirectory of the git repo (a monorepo, for example)
with no other config change. `deploydeck.yaml` itself can also be found by
walking up from where you run `deploydeck`, bounded at the git root.

```yaml
# OPTIONAL. The SFDX project's location relative to the GIT ROOT. Omit it
# entirely for a flat repo (deploydeck.yaml at the git root — the default,
# and every install that predates this key): the SFDX project root then
# defaults to the directory deploydeck.yaml was found in. Set it only when
# the SFDX project lives in a subdirectory of the git repo. Rejected if
# absolute or containing a ".." segment.
#
# Setting this does NOT change how delta.sourceDirs is read — see the note
# there. It also moves .deploydeck/ (runs, manifests, lock) to the project
# directory, so set it before you accumulate run history you care about.
# projectDir: up_saln0001_giss_salesforce

# Pipeline. Keys MUST be integration/uat/production (read by name to order the
# promotion); values are your branch names.
branches:
  integration: INT
  uat: UAT
  production: main

# Which org each target validates against. Key by branch name or a glob.
sandboxes:
  INT:
    alias: MY_INT_SANDBOX
    testLevel: RunLocalTests
  "Release/*":                 # any Release/... branch
    alias: MY_PREPROD_SANDBOX
    testLevel: RunLocalTests
  main:
    alias: MY_PROD_ORG
    testLevel: RunLocalTests

# Tickets in branch/commit names. `-?` = optional dash (PROJ-123 or PROJ123).
ticketPatterns:
  - "PROJ-?[0-9]+"

branchFormat: "deploy/{{ticket}}-to-{{target}}"   # tokens: {{ticket}}, {{target}}

# Delta package. sourceDirs is relative to the GIT ROOT — ALWAYS, and even
# when projectDir is set. Setting projectDir does not make these paths
# project-relative: if your project lives in a subdirectory, the subdirectory
# still belongs here. Getting this wrong does not raise an error — sgd simply
# matches nothing and produces an EMPTY package that validates green and
# deploys nothing. Copy the path from `git ls-files` output, not from
# sfdx-project.json.
#
#   flat repo:    sourceDirs: [force-app]
#   nested repo:  sourceDirs: [up_saln0001_giss_salesforce/force-app]
delta:
  sourceDirs:
    - force-app
  outputDir: .deploydeck/manifest/delta

# Differential Salesforce Code Analyzer (`sf code-analyzer run`). Optional:
# omit the block and it runs ENABLED by default (blocks doctor/startup if the
# `code-analyzer` sf plugin or configFile is missing, and blocks advancing on
# any violation increase vs. origin/<target>). Set enabled: false to opt out.
codeAnalyzer:
  enabled: true
  configFile: code-analyzer.yml   # relative to projectDir
  # ruleSelector: Recommended     # optional, e.g. Recommended or eslint
  # maxSeverity: 3                # optional, 1 (Critical) .. 5 (Info)
  failOnIncrease: true

# Profile Permission Guard (pure Go XML diff over *.profile-meta.xml).
# Optional: omit the block and it runs ENABLED by default, warning (without
# blocking) when objectPermissions, fieldPermissions or classAccesses change
# relative to origin/<target>. Set enabled: false to opt out.
profileGuard:
  enabled: true

# --- optional below ---

# Deploy gate: before the real deploy to a gated target, the run's PR must be
# approved by the listed reviewers, have no unresolved threads, carry
# DeployDeck's validation comment, and have a valid signature — or it's blocked.
gates:
  INT:
    enabled: true
    approvers: [alice, bob, carol]   # GitHub logins
    minApprovals: 1

# Run the real deploy. false (default) only shows the command.
quickDeploy:
  allowExecution: false

# Automatic promotion. Optional: omit the block and every key takes the
# default below. After you confirm the plan, DeployDeck runs the rest of the
# promotion on its own, up to the PR — see "Automatic promotion".
automation:
  # auto (default): continue alone after the plan. manual: wait for a key on
  # every screen.
  mode: auto
  # Title of the PR the automatic flow creates. formula (default):
  # "<ticket> - Promote changes to <target>". ai: wait for the local model's
  # suggestion and use it, falling back to the formula title if it fails;
  # requires ai.enabled: true.
  prTitle: formula
  # Checkpoints that always wait for you, even in auto. Any of: verification,
  # package, queue, push, pr. Default: none.
  stops: [queue]
  # Per-target mode, keyed by branch name or glob like sandboxes and gates.
  # An exact key wins over a glob. Only `mode` can be overridden.
  environments:
    "Release/*":
      mode: manual

# Local AI to draft the PR title/description. Optional: omit the block (or set
# enabled: false) and DeployDeck runs the same. If the model is unreachable it
# degrades silently — it never blocks the flow. Any OpenAI-compatible server
# (Ollama, LM Studio, llama.cpp).
ai:
  enabled: false
  endpoint: "http://localhost:11434"
  model: "qwen2.5-coder:3b"

# Release board (`deploydeck release status`). Optional: omit the block and
# every key takes the default below.
release:
  # Board columns, in order. Default: branches.integration, then any other
  # `branches` key (except integration/uat/production) sorted by key, then
  # branches.uat.
  environments: [INT, INTEG, UAT, UAT2]
  # Glob that recognizes release branches. Default: "Release/*".
  branchPattern: "Release/*"
  # A story merged into ANY of these is a release candidate. Each entry must
  # be one of the environments. Default: [branches.uat].
  candidateRequires: [UAT, UAT2]
  # How far back to look: Nd, Nw, Nm (days, weeks, calendar months) or a
  # YYYY-MM-DD date. Default: since the previous release reached production
  # (60 days when there is none).
  window: 6w

# Jira Cloud site and, optionally, a project key. Optional: omit the block and
# DeployDeck runs the same. Credentials NEVER go in this file — see "Jira".
jira:
  server: https://your-site.atlassian.net
  # With a project, the release board also shows what Jira says of each story.
  project: PROJ
  # Jira status names that mean "ready to release" and "released". Compared
  # ignoring case and surrounding spaces. Optional: with neither list the
  # board shows the Jira status but raises no disagreement warning.
  readyStatuses: ["LISTO PARA LIBERAR"]
  doneStatuses: ["COMPLETADO"]
  # Glob over Jira version names that selects the release versions, for the
  # board's "próxima release" line. Default: "Release *".
  releaseVersionPattern: "Release *"
```

`branches`, `sandboxes`, `ticketPatterns`, `branchFormat` and `delta` are
required; `projectDir`, `gates`, `quickDeploy`, `ai` and `jira` are optional and
default to off (`projectDir` defaults to a flat layout — see above).
`release` is optional too; its defaults are noted in the block above.
`automation` is optional and defaults to **on** (`mode: auto`): set
`mode: manual` to confirm every step yourself.

## Use

Run `deploydeck` from your project directory and follow the [flow](#the-flow)
above. To deploy: from the run history, press `x` on a validated run to open the
deploy screen, then type `DESPLEGAR`. On a gated target, DeployDeck checks
approvals, resolved threads, the validation comment and the signature first, and
blocks with the list of what's missing before touching the org.

### Automatic promotion

By default, once you confirm the plan preview DeployDeck runs the rest of the
promotion on its own — branch, cherry-picks, verification, delta, package,
deploy queue, validation, push, PR — and ends on the PR URL. You still choose
the ticket, the commits and the target. The plan preview always waits for you
and says what confirming starts:

```
Al confirmar, DeployDeck continúa solo: hace push de la rama y crea el PR.
```

**That confirmation is your consent for the push and for the PR.** Neither
asks again unless you configure a stop.

While it runs, a timeline above the screen shows where the run is
(`[OK]` done, `[..]` running, `[--]` pending, `[!!]` waiting for you, `[XX]`
failed):

```
  [OK] rama de promoción · [OK] cherry-picks · [OK] verificación · [OK] delta · [OK] package · [OK] cola de deploys · [..] validación · [--] push · [--] PR
```

The run stops on the existing screen, with `automático en pausa: <motivo>`,
when something needs a person:

| It stops on | When | Reason shown |
|---|---|---|
| Verification | the cherry-pick did not finish cleanly | `el cherry-pick no terminó limpiamente` |
| Verification | the promotion is partial | `la promoción es parcial: revisa los ficheros marcados` |
| Package | the package is empty | `el package está vacío` |
| Package | it has sensitive metadata types | `el package incluye tipos sensibles` |
| Package | it has destructive changes | `el package incluye cambios destructivos` |
| Code Analyzer | new violations appeared (`origin > target`) | `Code Analyzer detectó nuevas violaciones` |
| Code Analyzer | `sf code-analyzer run` failed | `Code Analyzer falló` |
| Profile Guard | object/field/class permissions changed in `*.profile-meta.xml` | `se detectaron cambios de permisos en perfiles` |
| Profile Guard | profile XML could not be parsed/read | `no se pudieron analizar los perfiles` |
| Deploy queue | the queue query failed | `no se pudo consultar la cola de deploys` |
| Validation result | the validation did not end in `Succeeded` (e.g. `SucceededPartial`) | `la validación no terminó en Succeeded` |
| Push | the push failed | `el push falló` |
| Push | the run validated nothing (a reused branch with nothing new to apply) | `esta corrida no tiene una validación exitosa` |
| PR | `gh pr create` failed | `la creación del PR falló` |
| Any checkpoint in `stops` | always | `parada configurada en automation.stops` |

A cherry-pick conflict, a branch collision and a failed delta or validation
stop the run on their own screens, as before.

- **Continue.** Press the key the screen already offers (`enter`, or `p` on
  the result and push screens) and the run goes on by itself. If you fix the
  blocker in place — `r` on a failed queue query, `o` on an empty package — it
  continues without another key. After you resolve a conflict it continues to
  the PR.
- **Take over.** Any back or edit key pauses the automatic run; it resumes
  when you move forward again.
- **Nothing is retried.** A failed push or PR waits for you.
- **Only a clean validation is pushed.** DeployDeck pushes on its own only
  after a validation of this run ended in `Succeeded`.

What each `stops` entry means:

| Entry | The run waits on | Until you press |
|---|---|---|
| `verification` | the post-pick verification | `enter` |
| `package` | the package summary | `enter` |
| `queue` | the deploy queue | `enter` |
| `push` | the validation result, before pushing | `p` (once; the push screen does not ask again) |
| `pr` | the PR data, after the push | `g`, then confirm |

Without an authenticated `gh` the run cannot create the PR. It ends on the
pushed branch and the compare URL and says so:
`Entregado sin PR: gh no está autenticado; abre el PR desde la URL de comparación.`

A run that you quit and resume keeps the mode it was launched in, unless the
configuration now makes its target manual.

Automatic mode ends at the PR. **The deploy stays manual**: quick deploy keeps
its gate check and the typed `DESPLEGAR`. Re-promotion and the standalone
delta and validation modes are step-by-step too.

To go back to confirming every step, set `automation.mode: manual`, for
everything or for some targets under `automation.environments`.

### Agent commands

For AI agents and scripts, DeployDeck runs the same promotion flow without a
terminal. What the screens ask for is a flag, a command never prompts, and it
ends with a result (JSON with `--json`) and an exit status. Where the TUI
would wait for a person the command exits `held` with the reason and the
allowed actions, and `resume` takes one decision.

| Command | Does | Effects |
|---|---|---|
| `deploydeck plan --ticket T --target B [--source S] [--commits a,b]` | builds the plan: commits, branch, org, warnings | none |
| `deploydeck promote --ticket T --target B [--source S] [--commits a,b] --yes` | runs the promotion up to the PR | branch, CheckOnly validation, push, PR |
| `deploydeck resume --run ID [--action continue\|abort\|reuse\|recreate\|override] [--confirm-recreate] [--allow-unvalidated]` | resumes a held run with a decision | per action |
| `deploydeck delta --base B` | generates the delta package of `HEAD` against `origin/B` | local files |
| `deploydeck validate --manifest P --target B` | validates a `package.xml` against the sandbox of `B` | CheckOnly validation |
| `deploydeck runs list` / `deploydeck runs show ID` | runs and their detail | none |

`deploydeck doctor` and `deploydeck release status` take `--json` too.

```sh
git fetch
deploydeck plan    --ticket PROJ-1 --target UAT --json
deploydeck promote --ticket PROJ-1 --target UAT --yes --json   # exit 2: held
deploydeck resume  --run PROJ-1-to-UAT-20261201205339 --action continue --json
```

| `status` | Exit | Meaning |
|---|---|---|
| `planned`, `delivered` | 0 | the plan was built; the PR exists |
| `held` | 2 | the run waits: read `holdReason`, `allowedActions` and `requires` |
| `validation_failed`, `canceled`, `aborted` | 3 | the run ended without a delivery |
| `delivered_without_pr` | 4 | the branch is pushed; `gh` is not authenticated, so there is no PR |
| `error` | 1 | the command failed; `error` says why |

- **`--yes` is the plan confirmation**, and with it the consent for the push
  and the PR. Without it `promote` only prints the plan.
- **No deploy.** Quick deploy and the typed confirmations (`DESPLEGAR`,
  `CANCELAR`, `BORRAR`) have no command and no action.
- **A target whose `automation.mode` is `manual` is not for agents.**
  `promote --yes` refuses it, and so does `resume --action` for a held run
  whose target became manual; `resume` without `--action` still prints it.
- **`recreate`** deletes the existing promotion branch and closes its PR: it
  also needs `--confirm-recreate`.
- **Pushing a branch the run did not validate** (a reused branch that already
  had every commit) is `continue` with `--allow-unvalidated`. A held outcome
  names the flag an allowed action needs in `requires`.
- **`resume` without `--action` decides nothing.** It prints the run and its
  allowed actions. For a run cut off while its validation was running it waits
  for the result and stops there; the push still needs `--action continue`.
- **Standalone runs are not resumed.** `resume` refuses the run of a `delta`
  or a `validate`.
- **Conflicts are resolved in the repository**: edit the files in
  `conflictedFiles`, `git add` them, then `resume --action continue`.
- **One command at a time per repository** (`.deploydeck/lock`). While a run is
  held the repository stays on its promotion branch.
- Hold reasons, step labels and warnings are the TUI's texts, in Spanish.

The full guide — the loop, one example per hold, every JSON field — is
[`docs/AGENTES.md`](docs/AGENTES.md) (in Spanish). The TUI's run history
resumes the same held runs with `enter`.

### Deploying to a test environment

Governance is opt-in per environment: a target with no `gates` entry (or
`enabled: false`) deploys with no PR, approvals or signature, and `gh` is not
needed. After a successful validation on such a target, the result screen offers
`x desplegar`; it opens the same `DESPLEGAR` confirmation as the run history, and
Esc/q return to the result.

- A branch not listed under `branches` is treated as production (fail-closed):
  no offer, and production rules apply. List the branch under any `branches` key
  except `production`; a branch named `main` is always production.
- The sandbox `testLevel` must be `RunLocalTests` or `RunAllTestsInOrg`: runs
  validated with `NoTestRun` or `RunSpecifiedTests` are not eligible.
- The deploy only runs with `quickDeploy.allowExecution: true`; otherwise the
  offer shows as unavailable with the reason and `x` does nothing.
- Gated and production targets never get the result-screen offer; they deploy
  from the run history, with the gate checked first.

```sh
deploydeck                    # launch the TUI
deploydeck doctor             # check prerequisites
deploydeck pr verify <url>    # confirm a PR was created by DeployDeck (exit 0 = ok)
deploydeck runs prune         # trim local run history
deploydeck release status     # read-only release board (see below)
deploydeck jira login         # verify a Jira API token and store it safely
deploydeck jira status        # where the Jira credentials come from, and whether Jira accepts them
deploydeck jira logout        # delete the stored Jira token
deploydeck --version
```

`pr verify` uses distinct exit codes (0 verified · 1 mismatch · 2 no marker ·
3 dev · 4 degraded), so it fits straight into CI.

### Release board

`deploydeck release status` shows, per story, which environment branches it is
merged into and whether it is a release candidate: merged into a required
environment and not yet in production. It reads merge commits only, so it needs
neither `gh` nor Jira; when Jira is configured it adds what Jira says next to
what git says (see [Jira on the board](#jira-on-the-board)).

```sh
deploydeck release status [TICKET] [--since <window>] [--release <branch>] [--all] [--no-jira]
```

- `TICKET` prints the detail of one story instead of the board. It is
  normalized like branch names are: `proj123` finds `PROJ-123`.
- `--since` sets where the window starts: `Nd`, `Nw`, `Nm` (days, weeks,
  calendar months ago) or a `YYYY-MM-DD` date. It wins over `release.window`;
  with neither, the window starts when the previous release reached production
  (60 days back when there is none).
- `--release <branch>` names the open release branch, without `origin/`. It
  adds a `RELEASE` column and the `EN RELEASE` section.
- `--all` lists the stories already in production instead of only counting them.
- `--no-jira` does not contact Jira: the board is printed from git alone, exactly
  as when Jira is not configured.

```
Tablero de release
Ventana: desde 2026-10-23 (release anterior: Release/Octubre2026)
Último fetch: 2026-11-26 12:55

CANDIDATAS (1)
  HISTORIA  INT  UAT  MAIN  RAMA
  PROJ-123  ✔    ✔    ·     feature/PROJ-123  ⚠ base ≠ UAT (1 de 2 commits sin equivalente)

EN CURSO (1)
  HISTORIA  INT  UAT  MAIN  RAMA
  PROJ-130  ✔    ·    ·     feature/PROJ-130  falta UAT

EN MAIN (39) — usar --all para listarlas

Resumen: 1 candidatas · 1 en curso · 0 en release · 0 sin ticket · 39 en main
```

```
$ deploydeck release status PROJ-123
PROJ-123
   INT   MERGEADO  #926  2026-11-23  feature/PROJ-123-INT
   UAT   MERGEADO  #927  2026-11-23  feature/PROJ-123-UAT
   MAIN  NO ESTÁ
CANDIDATA A RELEASE — NO ESTÁ EN MAIN
⚠ base ≠ UAT (1 de 2 commits sin equivalente)
```

`RAMA` is the story's base branch, the one with no environment suffix, which is
what goes to the release. A candidate carries a warning when that branch is
missing on the remote (`⚠ sin rama base`) or lacks commits that were merged into
the required environment (`⚠ base ≠ UAT`); the warning never changes the state.
DeployDeck's own promotion branches (the ones named after `branchFormat`, such
as `deploy/PROJ-123-to-UAT`) do not carry their base in their name, so for them
the base is the remote branch of the same ticket that is not a promotion
branch, has no environment suffix, and is not a release, environment or
production branch. With exactly one such branch, `RAMA` shows it and the check
compares against it; with none, `RAMA` shows the promotion branch and the row
may end with `⚠ sin rama base`; with several, the row ends with
`⚠ base no comparable`.
Merged branches with no ticket in their name are listed apart under
`SIN TICKET`.

The command is read-only: it never fetches, never writes to the repository and
creates no files. It reads the remote-tracking refs (`origin/<branch>`) as they
are, so run `git fetch` first; `Último fetch` shows how old the data is. The
columns, the release-branch glob, the candidate rule and the default window come
from the optional [`release:` block](#configure).

#### Jira on the board

When `jira.server` and `jira.project` are set and credentials are available
(`deploydeck jira login`, or the environment variables — see [Jira](#jira)),
the board also shows the Jira status of each story, where Jira and git disagree,
and the next release:

```
Tablero de release
Ventana: desde 2026-10-23 (release anterior: Release/Octubre2026)
Último fetch: 2026-11-26 12:55
Jira: your-site.atlassian.net · próxima release: Release 2026-12-16 (2026-12-16, faltan 20 días)

CANDIDATAS (2)
  HISTORIA  INT  UAT  MAIN  JIRA                RAMA
  PROJ-123  ✔    ✔    ·     EN PROGRESO         feature/PROJ-123  ⚠ sin rama base  ⚠ Jira no la da por lista
  PROJ-124  ✔    ✔    ·     LISTO PARA LIBERAR  feature/PROJ-124

EN CURSO (1)
  HISTORIA  INT  UAT  MAIN  JIRA                RAMA
  PROJ-130  ✔    ·    ·     LISTO PARA LIBERAR  feature/PROJ-130  falta UAT  ⚠ Jira la da por lista

Resumen: 2 candidatas · 1 en curso · 0 en release · 0 sin ticket · 0 en main
```

- **The `JIRA` column** holds the story's Jira status, or `—` when there is no
  data: a branch with no ticket, a ticket of another project, or an issue Jira
  did not return (it does not exist, or your account cannot see it). Only keys
  of `jira.project` are asked for.
- **Disagreement warnings** follow the row's other notes. They compare the row's
  state with `jira.readyStatuses` (R) and `jira.doneStatuses` (D); a rule applies
  only when the lists it mentions are configured, and a row gets at most one
  (`Jira la da por cerrada` wins):

  | Row state | Condition on the Jira status | Warning |
  |---|---|---|
  | `CANDIDATA`, `EN RELEASE` | R configured, status not in R and not in D | `⚠ Jira no la da por lista` |
  | `CANDIDATA`, `EN RELEASE`, `EN CURSO` | D configured, status in D | `⚠ Jira la da por cerrada` |
  | `EN CURSO` | R configured, status in R | `⚠ Jira la da por lista` |
  | `EN MAIN` | D configured, status not in D | `⚠ Jira sin cerrar` |

  A warning never changes the state of a row, and the summary line is the same
  with or without Jira.
- **The next-release line** names the Jira host and the next release: among the
  project's versions that are neither released nor archived and whose name
  matches `jira.releaseVersionPattern`, the one with the earliest date that is
  today or later. A version's date is its release date in Jira or, without one,
  the first `YYYY-MM-DD` in its name. The line reads `(2026-12-16, es hoy)` on
  the day, `faltan 1 día` the day before, shows only the name for a release
  without a date, and only the host when there is no next release.
- **The detail** of a ticket gains its summary, a `JIRA` line with the status and
  the fix versions, and the same warning as a last line:

  ```
  $ deploydeck release status PROJ-123
  PROJ-123 — Alta de expedientes
     INT   MERGEADO  #926  2026-11-23  feature/PROJ-123-INT
     UAT   MERGEADO  #927  2026-11-23  feature/PROJ-123-UAT
     MAIN  NO ESTÁ
     JIRA  EN PROGRESO · Release 2026-12-16
  CANDIDATA A RELEASE — NO ESTÁ EN MAIN
  ⚠ sin rama base
  ⚠ Jira no la da por lista
  ```

**Jira is optional and never makes the board fail.** Without `jira.server` and
`jira.project`, or with `--no-jira`, the output is exactly the board above this
section and nothing is read from the credential store or sent anywhere. When
Jira is configured but cannot be used, the board is printed as without Jira plus
one line saying why, and the command still exits 0:

```
Jira: no disponible (sin credenciales; ejecutar: deploydeck jira login)
Jira: no disponible (credenciales rechazadas; ejecutar: deploydeck jira login)
Jira: no disponible (jira: unexpected status 500 from /rest/api/3/search/jql)
```

(The detail of a ticket prints no such line: it is then exactly the detail
without Jira.) The one exception is a `jira:` block that is itself invalid: that
is a configuration error and fails the command, as it does for the `jira`
commands.

Jira is only read — identity, the board's issues and the project's versions —
and nothing read from it is written anywhere but the terminal. Summaries,
status names and version names are remote text and are cleaned before they are
printed: control characters and invisible format characters (bidirectional
overrides, zero-width characters) are removed and every run of whitespace
becomes one space. In the board a status longer than 40 characters is shortened
to 39 plus `…`; the detail prints it whole. Everything one run asks Jira shares
a 30-second limit; past it Jira is reported as unavailable and the board is
printed without it.

## Jira

DeployDeck can hold credentials for a Jira Cloud site. They are used for two
things: checking that Jira accepts them and that the configured project is
visible (`deploydeck jira status`, and a non-blocking line in
`deploydeck doctor`), and showing on the release board what Jira says of each
story (see [Jira on the board](#jira-on-the-board)). Jira is only ever read:
DeployDeck writes nothing to it.

Point DeployDeck at the site in `deploydeck.yaml`. `server` must be an `https`
URL with a host and nothing else; everything else is optional:

```yaml
jira:
  server: https://your-site.atlassian.net
  project: PROJ
  readyStatuses: ["LISTO PARA LIBERAR"]
  doneStatuses: ["COMPLETADO"]
  releaseVersionPattern: "Release *"
```

| Key | Meaning |
|-----|---------|
| `project` | The Jira project key. Needed for the release board to read Jira. |
| `readyStatuses` | Jira status names that mean "ready to release". |
| `doneStatuses` | Jira status names that mean "released". |
| `releaseVersionPattern` | Glob over Jira version names that selects the release versions. Default `Release *`. |

Status names are compared ignoring case and surrounding spaces, and no entry of
either list may be empty. The two lists only drive the board's disagreement
warnings: with neither, the board still shows the Jira status. Setting any of
these keys without `server` is rejected.

Create a **classic API token** at
<https://id.atlassian.com/manage-profile/security/api-tokens> ("Create API
token"), then:

```sh
deploydeck jira login     # asks for the account e-mail, then the token (hidden)
deploydeck jira status    # server, credential source, identity and project checks
deploydeck jira logout    # deletes the stored token of the configured server
```

`login` checks the credentials against Jira **before** saving anything: a token
Jira rejects, or an account that cannot see `jira.project`, is never stored.
`status` exits 1 when there are no credentials, when Jira rejects them or when
the project is not visible.

**Where the token is stored.** In the operating system's credential store, one
entry per Jira server (service `deploydeck-jira`, account = the server host):

| OS | Store |
|----|-------|
| macOS | Keychain |
| Windows | Credential Manager |
| Linux | Secret Service (GNOME Keyring, KWallet, …) |

The token is never written to `deploydeck.yaml`, `.deploydeck/`, run artifacts,
logs or command output, and no command takes it as an argument, so it stays out
of your shell history and the process list.

**Non-interactive login.** `--token-stdin` reads the token from standard input
(first line) and requires `--email`; when standard input is a terminal the token
is still read hidden. Pipe it from your secret manager — do not type the token
into the command line:

```sh
op read "op://Private/Jira API token/credential" |
  deploydeck jira login --email you@example.com --token-stdin
```

**Environment variables.** Where there is no credential store (CI, a headless
Linux box), set these three variables instead of running `login`; they take
precedence over the stored entry:

```sh
export DEPLOYDECK_JIRA_HOST=giss.atlassian.net   # the host of jira.server (with its port, if any)
export DEPLOYDECK_JIRA_EMAIL=you@example.com
export DEPLOYDECK_JIRA_TOKEN=...                 # inject from the CI secret store
```

`DEPLOYDECK_JIRA_HOST` binds the credentials to one server: they are used only
when it equals the host of `jira.server` (case-insensitive). If it names another
host DeployDeck refuses to send them and reports an error, so a repository whose
`deploydeck.yaml` points at a different server never receives your token.
Setting only one or two of the three is an error. `JIRA_API_TOKEN` is
deliberately not read.

## Notes

- **Provenance.** Every DeployDeck PR carries a signed marker; release builds
  inject the signing secret at build time, `dev` builds sign a `dev` marker.
  `deploydeck pr verify` re-checks it.
- **Deploy gate** fails **closed**: if the PR can't be resolved or GitHub can't
  be reached, the deploy is blocked, never allowed.
- **Version.** `--version` reports the value baked in via `-ldflags`; a plain
  `go build`/`go run` reports `dev`. On startup DeployDeck does one 3s
  best-effort check for a newer release and shows a one-line banner if there is
  one — silent otherwise, no credentials sent.

## Releasing

Push a semver tag; [GoReleaser](https://goreleaser.com) builds the binaries and
publishes the GitHub Release, Homebrew cask and Scoop manifest:

```sh
git tag v1.3.2 && git push origin v1.3.2
```

Every PR runs `goreleaser check` + a `--snapshot` dry-run in CI. Setup history is
in [`docs/ACTIVATION-CHECKLIST.md`](docs/ACTIVATION-CHECKLIST.md).
