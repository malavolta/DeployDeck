# Profile Permission Guard

## Purpose

Warns users when a promotion modifies `objectPermissions`, `fieldPermissions`,
or `classAccesses` inside Salesforce profile files (`*.profile-meta.xml`)
relative to `origin/<target>`. Implemented in pure Go (`encoding/xml`) with no
external CLI dependency.

## Requirements

### Requirement: Optional Configuration, Enabled By Default

The `profileGuard` section in `deploydeck.yaml` SHALL be optional and enabled
by default when loaded via `config.Load` (`enabled: false` opts out). Bare
`config.Config{}` literals resolve to disabled.

### Requirement: Semantic XML Diff Of Monitored Permissions

Between `CodeAnalyzer` and `QueueReview`, DeployDeck SHALL inspect changed
`*.profile-meta.xml` files (`git diff --name-only --diff-filter=ACMR -z
origin/<target>...HEAD`, scoped to `projectDir`), comparing `git show
origin/<target>:<path>` against the working tree file on `HEAD`.

- Added, removed, and modified entries in `objectPermissions`,
  `fieldPermissions`, and `classAccesses` MUST be reported.
- Unrelated profile XML changes (such as `tabVisibilities` or
  `layoutAssignments`) and element reordering MUST be ignored.

#### Scenario: Permission changes warn without blocking

- **GIVEN** a promotion changes `Account` `allowDelete` from `false` to `true`
  in `Admin.profile-meta.xml`
- **WHEN** `StateProfileGuard` finishes
- **THEN** the automatic flow pauses with
  `automático en pausa: se detectaron cambios de permisos en perfiles`, lists
  each change, allows pressing `Enter` to continue, and in headless mode
  returns `status: "held"` (exit `2`) with `allowedActions: ["continue"]` and
  the `profileGuard` JSON payload.
