# Delta for Auto Promotion

Implements HU-024 (`docs/HISTORIAS.md`). "The pilot" is the part of the TUI that confirms screens on the user's behalf. It is engaged when the run was launched in automatic mode and it is not paused. Scenarios run through `Model.Update`/`View` under the Ascii profile.

## ADDED Requirements

### Requirement: Automation Configuration

`deploydeck.yaml` SHALL accept an optional `automation` section with `mode` (`auto` or `manual`), `prTitle` (`formula` or `ai`), `stops` (a list of checkpoint names) and `environments` (a map from a target branch or glob to an entry with `mode`). Loading the file SHALL default an omitted `mode` to `auto` and an omitted `prTitle` to `formula`. A configuration value that was never loaded from a file SHALL resolve to manual.

The effective mode of a target SHALL be resolved in this order: the `environments` entry whose key equals the target; else the first `environments` key, in sorted order, that matches the target as a glob; else the top-level `mode`. An `environments` entry SHALL override only `mode`, and an entry with an empty `mode` SHALL inherit the top-level one.

Validation SHALL fail with exactly these texts:

| Condition | Error |
|---|---|
| `mode` is not `auto` or `manual` | `config: automation.mode "<value>" must be auto or manual` |
| `prTitle` is not `formula` or `ai` | `config: automation.prTitle "<value>" must be formula or ai` |
| A `stops` entry is not a checkpoint name | `config: automation.stops entry "<value>" is not a checkpoint (allowed: verification, package, queue, push, pr)` |
| An `environments` entry has an invalid `mode` | `config: automation.environments "<key>" has mode "<value>", must be auto or manual` |
| `prTitle` is `ai` and the `ai` section is not enabled | `config: automation.prTitle is ai but ai is not enabled` |

#### Scenario: An omitted section is automatic
- GIVEN a `deploydeck.yaml` with no `automation` section
- WHEN it is loaded
- THEN every target resolves to automatic mode with the `formula` title policy and no stops

#### Scenario: A target overrides the mode
- GIVEN `mode: auto` and `environments: {"Release/*": {mode: manual}}`
- WHEN the mode of `Release/Octubre2026` and of `UAT` is resolved
- THEN `Release/Octubre2026` is manual and `UAT` is automatic

#### Scenario: An exact key wins over a glob
- GIVEN `environments` with `"Release/*": {mode: manual}` and `"Release/Hotfix": {mode: auto}`
- WHEN the mode of `Release/Hotfix` is resolved
- THEN it is automatic

#### Scenario: An unknown stop is rejected
- GIVEN `stops: [deploy]`
- WHEN the configuration is validated
- THEN it fails with `config: automation.stops entry "deploy" is not a checkpoint (allowed: verification, package, queue, push, pr)`

#### Scenario: The ai title needs ai enabled
- GIVEN `prTitle: ai` and no enabled `ai` section
- WHEN the configuration is validated
- THEN it fails with `config: automation.prTitle is ai but ai is not enabled`

### Requirement: Automatic Run Starts At The Plan Confirmation

The plan preview SHALL always wait for the user. Confirming it SHALL launch the run in automatic mode when, and only when, the run is a normal ticket promotion (not a re-promotion and not a standalone mode) and its target resolves to automatic. A re-promotion requested on a run with no next environment falls back to the normal promotion flow and SHALL count as a normal promotion. When that holds, the plan preview SHALL show `Al confirmar, DeployDeck continúa solo: hace push de la rama y crea el PR.` before its footer. That confirmation SHALL be the user's consent for the push and for the PR creation of the run.

#### Scenario: Confirming the plan launches an automatic run
- GIVEN the plan preview of a promotion whose target resolves to automatic
- WHEN the user presses `enter`
- THEN the branch is created and the run is automatic

#### Scenario: The plan preview states the consent
- GIVEN the plan preview of a promotion whose target resolves to automatic
- WHEN the view renders
- THEN it contains `Al confirmar, DeployDeck continúa solo: hace push de la rama y crea el PR.`

#### Scenario: A manual target shows no consent line and stays manual
- GIVEN the plan preview of a promotion whose target resolves to manual
- WHEN the view renders and the user presses `enter`
- THEN the consent line is absent and every later screen waits for its key

#### Scenario: Re-promotion and standalone modes are never automatic
- GIVEN a re-promotion, a standalone delta or a standalone validation, with `mode: auto`
- WHEN the run advances
- THEN no screen is confirmed on the user's behalf

### Requirement: The Pilot Runs The Screen's Own Confirmation

After every message, while the pilot is engaged and the flow waits on a checkpoint that nothing holds, the pilot SHALL run the same action the checkpoint's confirmation key runs. It SHALL NOT take a path the manual flow does not have. When that action does not move the flow forward, the pilot SHALL pause and show the action's notice as the reason. The pilot SHALL NOT retry a failed step.

#### Scenario: A clean promotion ends on the PR with no further key
- GIVEN an automatic run, a clean cherry-pick, a clean package, a queue query that succeeds, a validation that ends in `Succeeded` and an authenticated `gh`
- WHEN each step finishes
- THEN the next one starts with no key pressed, exactly one push and one `gh pr create` run, and the screen ends on the PR URL

#### Scenario: Manual mode waits on every screen
- GIVEN a manual run on any checkpoint
- WHEN the step before it finishes
- THEN the screen waits for its confirmation key and no command runs

### Requirement: Checkpoints And Holds

The pilot SHALL confirm only these checkpoints, and SHALL pause instead of confirming when the hold condition is met:

| Checkpoint | Applies when | Holds when | Reason shown |
|---|---|---|---|
| Pick verification | the verification screen is shown | the cherry-pick did not finish cleanly | `el cherry-pick no terminó limpiamente` |
| | | the verification reports a partial promotion | `la promoción es parcial: revisa los ficheros marcados` |
| Package review | the package summary is shown | the package is empty and not overridden | `el package está vacío` |
| | | it includes sensitive types | `el package incluye tipos sensibles` |
| | | it includes destructive changes | `el package incluye cambios destructivos` |
| Queue review | the queue query finished | the query failed | `no se pudo consultar la cola de deploys` |
| Succeeded | the success screen of a run with a promotion branch, with no inline branch delete in progress | the validation did not end in `Succeeded` | `la validación no terminó en Succeeded` |
| Push confirm | the push command is shown, before the push | a previous push failed | `el push falló` |
| | | this run has no successful validation | `esta corrida no tiene una validación exitosa` |
| PR ready | the push finished, `gh` is authenticated, no PR exists and no AI suggestion is pending | a previous creation failed | `la creación del PR falló` |

The pilot SHALL push on its own only after a validation of the same run ended in `Succeeded`. A report left by an earlier run of the same session SHALL NOT count. After a `SucceededPartial` result, `p` on the success screen is the user's push decision and the push confirmation SHALL NOT ask again.

The conflict, branch-collision, delta-failure, validation-failure and error screens are not checkpoints: the pilot does nothing there. Once the user resolves a conflict and the flow reaches the pick verification, the pilot SHALL continue.

#### Scenario: A partial promotion holds
- GIVEN an automatic run whose verification reports partial files
- WHEN the verification screen is reached
- THEN the flow stays there, no command runs and the view shows `automático en pausa: la promoción es parcial: revisa los ficheros marcados`

#### Scenario: An empty, sensitive or destructive package holds
- GIVEN an automatic run whose package is empty, has sensitive types or has destructive changes
- WHEN the package review is reached
- THEN the flow stays there with the matching reason

#### Scenario: A failed queue query holds
- GIVEN an automatic run whose queue query fails for a reason other than permissions
- WHEN the result lands
- THEN the flow stays on the queue review with `automático en pausa: no se pudo consultar la cola de deploys`

#### Scenario: A partial validation is not pushed
- GIVEN an automatic run whose validation ends in `SucceededPartial`
- WHEN the success screen is reached
- THEN no push runs and the view shows `automático en pausa: la validación no terminó en Succeeded`
- AND WHEN the user presses `p`
- THEN the push runs without a second confirmation

#### Scenario: A reused branch with nothing new is not pushed
- GIVEN an automatic run that reused a branch with no new commit to apply
- WHEN the push confirmation is reached
- THEN no push runs and the view shows `automático en pausa: esta corrida no tiene una validación exitosa`

#### Scenario: A previous run's validation does not count
- GIVEN a session where an earlier run ended in `Succeeded`
- WHEN a new automatic run reuses a branch with nothing new to apply
- THEN the push confirmation holds

#### Scenario: A failed push holds and is not retried
- GIVEN an automatic run whose push fails
- WHEN the failure lands
- THEN exactly one push ran and the view shows `automático en pausa: el push falló`
- AND WHEN the user presses `p`
- THEN the push runs again

#### Scenario: A failed PR creation holds and is not retried
- GIVEN an automatic run whose `gh pr create` fails
- WHEN the failure lands
- THEN exactly one creation ran and the view shows `automático en pausa: la creación del PR falló`

#### Scenario: A resolved conflict continues to the PR
- GIVEN an automatic run stopped on the conflict screen
- WHEN the user resolves the conflict and the cherry-pick finishes cleanly
- THEN the pilot confirms the verification and the following checkpoints

### Requirement: Configured Stops

A checkpoint named in `automation.stops` SHALL always pause the pilot with the reason `parada configurada en automation.stops`. The names are `verification`, `package`, `queue`, `push` (the success screen) and `pr`. The push confirmation has no name: with the `push` stop, `p` on the success screen is the push decision and the push confirmation advances on its own. When a checkpoint both holds and is a configured stop, the hold reason SHALL be shown.

#### Scenario: A queue stop waits for enter
- GIVEN an automatic run with `stops: [queue]`
- WHEN the queue query succeeds
- THEN the flow stays on the queue review with `automático en pausa: parada configurada en automation.stops`
- AND WHEN the user presses `enter`
- THEN the validation starts and the run continues on its own

#### Scenario: A push stop waits for p once
- GIVEN an automatic run with `stops: [push]` whose validation ended in `Succeeded`
- WHEN the user presses `p` on the success screen
- THEN the push runs without a second `p`

#### Scenario: A hold reason wins over a stop
- GIVEN an automatic run with `stops: [queue]` whose queue query failed
- WHEN the result lands
- THEN the reason shown is `no se pudo consultar la cola de deploys`

### Requirement: Pause And Re-Engage

A key that moves the flow back (back or edit) SHALL pause the pilot. A key that returns the flow to the selection or to the plan preview, from any screen including the branch collision, SHALL end the automatic run until a plan is confirmed again, so a result that arrives late cannot carry it on. A cancel request the user confirmed with `CANCELAR` SHALL pause the pilot whatever Salesforce answers. A key that moves the flow forward SHALL re-engage it, so the advance key of the screen it paused on resumes the automatic run. Screens outside the flow from selection to the PR SHALL NOT change the pause state, with two exceptions: returning to the main menu SHALL end the automatic run, and resuming a run from the run history SHALL set the pilot from that run's record and the current configuration.

While the pilot is paused with a reason and the flow is on a checkpoint, the view SHALL show `automático en pausa: <motivo>`. A pause caused by the user's own back or edit key SHALL show no line.

When the pilot paused on a checkpoint's hold and the user clears that blocker on the same screen (a retried queue query that succeeds, `o` on an empty package), the pilot SHALL continue by itself. A configured stop SHALL wait for the screen's advance key. When a blocker appears on a screen paused by a configured stop (a retried queue query that fails), the blocker SHALL become the reason shown; once it clears, the configured stop SHALL still wait for its key. A configured stop that was never released SHALL keep the pilot paused even if the flow moves on by itself to a later checkpoint; there the later checkpoint's own blocker, if any, SHALL be the reason shown.

The empty-package override SHALL apply only to the package it was given for: every newly generated package SHALL start not overridden.

#### Scenario: A back key pauses
- GIVEN an automatic run on the push confirmation
- WHEN the user presses `esc`
- THEN the success screen is shown, no push runs on its own and no pause line is shown

#### Scenario: The advance key re-engages
- GIVEN an automatic run paused on the pick verification by a partial promotion
- WHEN the user presses `enter`
- THEN the delta is generated, the pause line is gone and the following checkpoints are confirmed by the pilot

#### Scenario: A cleared blocker resumes
- GIVEN an automatic run paused by a failed queue query
- WHEN the user presses `r` and the query succeeds
- THEN the validation starts with no further key

#### Scenario: A configured stop does not resume on its own
- GIVEN an automatic run paused on the queue review by `stops: [queue]`
- WHEN any later message arrives that is not the screen's advance key
- THEN the flow stays on the queue review and no command runs

#### Scenario: Returning to the main menu ends the automatic run
- GIVEN an automatic run
- WHEN the user returns to the main menu
- THEN the run is no longer automatic in this session
- AND a standalone mode or a re-promotion started next waits for a key on every screen

### Requirement: PR Title Policy

With `prTitle: formula`, an engaged pilot SHALL create the PR with the formula title and SHALL NOT request an AI suggestion. With `prTitle: ai`, the suggestion SHALL be requested after the push, the pilot SHALL wait while it is pending and SHALL create the PR with the suggested title and description. When the request fails, the pilot SHALL create the PR with the formula title.

#### Scenario: The formula policy requests nothing
- GIVEN an automatic run with `prTitle: formula`, AI configured and an authenticated `gh`
- WHEN the push finishes
- THEN no suggestion is requested and `gh pr create --title` receives `<ticket> - Promote changes to <target>`

#### Scenario: The ai policy waits and uses the suggestion
- GIVEN an automatic run with `prTitle: ai`
- WHEN the push finishes
- THEN no PR is created while the suggestion is pending
- AND WHEN the suggestion arrives
- THEN `gh pr create` receives the suggested title

#### Scenario: A failed suggestion falls back
- GIVEN an automatic run with `prTitle: ai` whose suggestion request fails
- WHEN the failure lands
- THEN the PR is created with the formula title

### Requirement: Delivered Without A PR

Without an authenticated `gh`, an automatic run SHALL end on the pushed branch and the compare URL, SHALL create no PR, and the push-preparation screen SHALL state `Entregado sin PR: gh no está autenticado; abre el PR desde la URL de comparación.` A manual run SHALL NOT show that line.

#### Scenario: Unauthenticated gh ends on the compare URL
- GIVEN an automatic run whose push finished and `gh` is not authenticated
- WHEN the screen renders
- THEN no `gh pr create` ran, the compare URL is shown and the delivered-without-PR line is shown

### Requirement: Resume Honors The Launch Mode

The run record SHALL store whether the run was launched in automatic mode, in an optional field `auto`. A record without it SHALL load as a manual run. Resuming a run SHALL restore automatic mode only when the record says so and the configuration still resolves the run's target to automatic.

#### Scenario: An automatic run resumes automatic
- GIVEN a run recorded with `auto: true` whose target still resolves to automatic
- WHEN it is resumed
- THEN the pilot confirms its checkpoints

#### Scenario: A target that is manual now resumes manually
- GIVEN a run recorded with `auto: true` whose target now resolves to manual
- WHEN it is resumed
- THEN every screen waits for its key

#### Scenario: An older record resumes manually
- GIVEN a `run.json` with no `auto` field
- WHEN it is resumed
- THEN every screen waits for its key

### Requirement: Progress Steps

A pure function of the model SHALL return the steps of a run, in this order: `rama de promoción`, `cherry-picks`, `verificación`, `delta`, `package`, `cola de deploys`, `validación`, `push`, `PR`. Each step SHALL have exactly one status: done, running, pending, held or failed. Steps before the current one SHALL be done and steps after it SHALL be pending. Outside the flow from branch creation to the PR result the function SHALL return no steps.

The current step and its status SHALL be:

| Screen | Step | Status |
|---|---|---|
| Branch creation | rama de promoción | running |
| Branch collision | rama de promoción | held |
| Cherry-picking | cherry-picks | running |
| Conflict | cherry-picks | held |
| Aborted | cherry-picks | failed |
| Pick verification, package review | its own step | held while the pilot is paused, else running |
| Delta generation, validation start | its own step | failed when the screen shows an error, else running |
| Queue review | cola de deploys | failed when the query failed; else held while paused; else running |
| Validation polling, cancel confirmation | validación | running |
| Validation failed or canceled | validación | failed |
| Succeeded | push | held while the pilot is paused, else pending |
| Push confirmation | push | failed after a failed push; else held while paused; else running |
| Pushing | push | running |
| After the push | PR | every step done when the PR URL exists; failed after a failed creation; pending without an authenticated `gh`; else held while paused; else running |

On the success screen and the push screens of a run with no successful validation, `verificación`, `delta`, `package`, `cola de deploys` and `validación` SHALL be pending, not done.

#### Scenario: Verification held
- GIVEN an automatic run paused on the pick verification
- WHEN the steps are derived
- THEN the first two are done, `verificación` is held and the rest are pending

#### Scenario: Validation failed
- GIVEN an automatic run whose validation ended in `Failed` or `Canceled`
- WHEN the steps are derived
- THEN the first six are done, `validación` is failed, and `push` and `PR` are pending

#### Scenario: PR created
- GIVEN an automatic run whose PR URL exists
- WHEN the steps are derived
- THEN all nine are done

#### Scenario: Delivered without a PR
- GIVEN an automatic run whose push finished and `gh` is not authenticated
- WHEN the steps are derived
- THEN the first eight are done and `PR` is pending, not failed

### Requirement: Out Of Scope Stays Manual

Automatic mode SHALL end at the PR. Quick deploy SHALL keep its gate check and its typed `DESPLEGAR` confirmation in every mode, and SHALL NOT be a checkpoint. Re-promotion to a next environment and the standalone modes SHALL keep their step-by-step flow.

#### Scenario: Quick deploy is never automatic
- GIVEN an automatic run on an ungated target
- WHEN it ends on the PR
- THEN no `sf project deploy quick` ran, and none runs until the user opens the deploy screen and types `DESPLEGAR`
