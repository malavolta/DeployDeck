# Code Analyzer Differential Validation

## Purpose

Runs differential Salesforce Code Analyzer (`sf code-analyzer run`) checks between
package review and the deploy queue so promotions cannot introduce new static
analysis violations relative to the target branch.

## Requirements

### Requirement: Optional Configuration, Enabled By Default

The `codeAnalyzer` section in `deploydeck.yaml` SHALL be optional and enabled
by default when loaded via `config.Load`.

- `enabled` defaults to `true` (explicit `false` disables both the prerequisite
  check and the promotion step).
- `configFile` defaults to `code-analyzer.yml` relative to `projectDir`.
- `ruleSelector` is optional and passed as `--rule-selector`.
- `maxSeverity` is optional and MUST be between `1` and `5`.
- `failOnIncrease` defaults to `true`.

#### Scenario: Omitted codeAnalyzer block uses defaults

- **GIVEN** a `deploydeck.yaml` that omits `codeAnalyzer`
- **WHEN** `config.Load` reads the file
- **THEN** `enabled` is `true`, `failOnIncrease` is `true`, and `configFile`
  defaults to `code-analyzer.yml`.

### Requirement: Blocking Prerequisite Check And Auto-Install

When `codeAnalyzer.enabled` is `true`, `deploydeck doctor` and the TUI's
`StatePrereqCheck` MUST fail with a blocking status when either the
`code-analyzer` Salesforce CLI plugin is not installed or the configured
`configFile` does not exist in `projectDir`.

#### Scenario: Missing plugin offers confirmation-gated install

- **GIVEN** `codeAnalyzer.enabled` is `true` and `sf plugins --json` does not
  list `code-analyzer`
- **WHEN** the user is on `StatePrereqCheck`
- **THEN** the check is reported as blocking with fix command
  `sf plugins install code-analyzer`, and pressing `i` prompts for explicit
  confirmation (`y`/`n`) before running `sf plugins install code-analyzer` and
  re-running prerequisite checks.

### Requirement: Differential Target-Then-Source Analysis

Between `PackageReview` and `QueueReview`, DeployDeck MUST compute affected
files with `git diff --name-only --diff-filter=ACMR -z origin/<target>...HEAD`,
scoped to `projectDir`. It MUST scan the target branch FIRST using a temporary
detached `git worktree` (scanning only files that already exist on target) and
clean up the worktree before returning, then scan `HEAD`. All external commands
SHALL run through `internal/exec.Runner` without a shell.

#### Scenario: New file starts with zero target violations

- **GIVEN** a promotion adds `force-app/new.js` and modifies `force-app/a.js`
- **WHEN** Code Analyzer runs
- **THEN** target scanning only scans `force-app/a.js` in the temporary detached
  worktree, source scanning scans both files on `HEAD`, and `force-app/new.js`
  is compared against a baseline count of `0`.

### Requirement: No-Regression Comparison And Blocking On Increase

Violations MUST be grouped by `(file, engine, rule)`. When `after > before` for
any key and `failOnIncrease` is `true`, or when Code Analyzer fails to run,
DeployDeck MUST block advancing to `QueueReview`/`Validate` until resolved.

#### Scenario: Increased violations block TUI and return held JSON

- **GIVEN** `force-app/a.js` has `1` `no-magic-numbers` violation on target and
  `3` on `HEAD`
- **WHEN** the differential scan completes
- **THEN** the automatic flow pauses with
  `automático en pausa: Code Analyzer detectó nuevas violaciones`, `Enter` is
  blocked (only `r`, `Esc`, and `q` act), the summary displays
  `force-app/a.js · no-magic-numbers (eslint): 1 → 3 (+2)` with detailed
  `file:line` violations, and headless/agent mode exits with status `2`
  (`status: "held"`, `allowedActions` omitted, and structured `codeAnalyzer`
  JSON).
