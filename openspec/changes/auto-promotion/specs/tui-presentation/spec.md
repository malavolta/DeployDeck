# Delta for TUI Presentation

Three lines are added to the screens of an automatic run (`auto-promotion` capability). No existing requirement changes: none of them is rendered for a manual run. Scenarios run through `Model.View` under the Ascii profile.

## ADDED Requirements

### Requirement: Manual-Mode Views Stay Byte-Identical

For a run that is not automatic, `View()` SHALL return exactly the update banner followed by the screen body, as before this change. The golden, footer-parity and view tests SHALL pass unmodified.

#### Scenario: Manual run renders the body alone
- GIVEN a manual run on any screen, with no update available
- WHEN the view renders
- THEN the output equals the screen body

### Requirement: Plan Preview States The Automatic Consent

When the target of a normal promotion resolves to automatic mode, the plan preview SHALL show, after the planned commands and before the footer, the line `Al confirmar, DeployDeck continúa solo: hace push de la rama y crea el PR.` indented by two spaces. Otherwise the plan preview SHALL be unchanged.

#### Scenario: Automatic target
- GIVEN the plan preview of a promotion whose target resolves to automatic
- WHEN the view renders
- THEN the consent line is present

#### Scenario: Manual target
- GIVEN the plan preview of a promotion whose target resolves to manual
- WHEN the view renders
- THEN the consent line is absent

### Requirement: Automatic Pause Line

While the pilot is paused with a reason and the flow is on one of its checkpoints, `View()` SHALL show the line `automático en pausa: <motivo>` in the warning color, after the update banner and before the timeline and the screen body. The line SHALL NOT be shown on any other screen the user visits meanwhile, nor when the user paused the pilot with a back or edit key.

#### Scenario: Held checkpoint shows the reason
- GIVEN an automatic run held on the pick verification by a partial promotion
- WHEN the view renders
- THEN it contains `automático en pausa: la promoción es parcial: revisa los ficheros marcados`

#### Scenario: The line stays on its screen
- GIVEN an automatic run paused with a reason
- WHEN the user moves to a screen that is not a checkpoint
- THEN the pause line is not shown there

### Requirement: Automatic Run Progress Timeline

For a run launched in automatic mode, on every screen from branch creation to the PR result, `View()` SHALL show a timeline of the run's steps (`auto-promotion`: "Progress Steps") above the screen body and below the pause line. Each step SHALL be rendered as its status token followed by its label, steps SHALL be separated by ` · `, and each line SHALL be indented by two spaces:

| Status | Token |
|---|---|
| done | `[OK]` |
| running | `[..]` |
| pending | `[--]` |
| held | `[!!]` |
| failed | `[XX]` |

The tokens SHALL use the semantic colors of "Semantic Color And Visual Hierarchy". When the window width is known, the timeline SHALL break between steps so that no line is wider than the window; when it is unknown it SHALL be one line. The screen body SHALL be rendered for the window height that remains under the pause line and the timeline. The timeline SHALL NOT be shown for a manual run, before the branch is created (selection, plan preview), on the error, history, cleanup and quick-deploy screens, or over the help overlay. When the PR exists, the timeline SHALL end with `[OK] PR` and the screen body SHALL show the PR URL.

#### Scenario: Timeline while the validation runs
- GIVEN an automatic run polling its validation, with an unknown window width
- WHEN the view renders
- THEN its first line is `  [OK] rama de promoción · [OK] cherry-picks · [OK] verificación · [OK] delta · [OK] package · [OK] cola de deploys · [..] validación · [--] push · [--] PR`
- AND the screen body follows it unchanged

#### Scenario: Timeline below the pause line
- GIVEN an automatic run held on the pick verification
- WHEN the view renders
- THEN the pause line comes first, then the timeline with `[!!] verificación`, then the screen header

#### Scenario: Timeline wraps to the window
- GIVEN an automatic run and a 60-column window
- WHEN the view renders
- THEN the timeline spans more than one line, no line is wider than 60 cells and every step is present

#### Scenario: Timeline ends on the PR
- GIVEN an automatic run whose PR was created
- WHEN the view renders
- THEN the timeline ends with `[OK] push · [OK] PR` and the screen shows the PR URL

#### Scenario: Delivered without a PR keeps the PR step pending
- GIVEN an automatic run whose push finished without an authenticated `gh`
- WHEN the view renders
- THEN the timeline ends with `[OK] push · [--] PR`

#### Scenario: No timeline before the branch exists
- GIVEN the plan preview of an automatic promotion
- WHEN the view renders
- THEN no timeline is shown

## MODIFIED Requirements

None.

## REMOVED Requirements

None.
