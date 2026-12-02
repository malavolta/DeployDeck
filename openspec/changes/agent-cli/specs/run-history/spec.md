# Delta for Run History

The run history resumes a run held on any screen, not only one mid cherry-pick or with a validation in flight (HU-025).

## ADDED Requirements

None.

## MODIFIED Requirements

### Requirement: Enter On A Resumable Run Initiates Resume

Pressing `Enter` on a resumable run SHALL resume it. A run is resumable when it has an in-progress cherry-pick or a non-terminal `jobId` (the same routing as startup resume-detection), or when its record has a `holdPoint` other than `cherry_pick_conflict` (rebuilt as `run-resume` "Resume From Every Hold Point" says). `Enter` is a binding of the history state ONLY while the selected row is resumable: on a non-resumable row the footer MUST NOT advertise `Enter reanudar` and the handler MUST NOT act on `Enter`. The footer MUST reflect the selected row as the cursor moves. The detail of a selected held run SHALL show `En pausa: <where>`, where `<where>` is `colisión de rama`, `verificación de los picks`, `generación del delta`, `revisión del package`, `cola de deploys`, `inicio de la validación`, `validación exitosa`, `validación fallida`, `validación cancelada`, `confirmación del push` or `PR pendiente`. While the checks of a resume are in flight the history SHALL show `Reanudando <id>...` and SHALL ignore every key but `ctrl+c`. A refused resume SHALL stay on the history with its reason, until the next key.
(Previously: only a run with an in-progress cherry-pick or a non-terminal `jobId` was resumable.)

#### Scenario: Enter on a conflicted run resumes to the conflict screen
- GIVEN the selected run is in `CherryPickConflict` with a matching in-progress cherry-pick
- WHEN the user presses `Enter`
- THEN the TUI routes to the conflict screen with the run's rehydrated context

#### Scenario: Enter on a run with a jobId resumes to polling
- GIVEN the selected run has a non-terminal `jobId`
- WHEN the user presses `Enter`
- THEN the TUI re-attaches `deploy report` polling for that `jobId`

#### Scenario: Terminal row neither advertises nor acts on Enter
- GIVEN the selected run reached a terminal status (e.g. `Succeeded`, `Canceled`) and its record has no `holdPoint`
- WHEN the view renders
- THEN the footer does not contain `Enter reanudar`
- AND WHEN the user presses `Enter`
- THEN the state is unchanged, no command is returned and the detail view remains shown

#### Scenario: Footer follows the cursor
- GIVEN history with a resumable row followed by a terminal row
- WHEN the cursor moves from the first to the second
- THEN `Enter reanudar` disappears from the footer, and returns when the cursor moves back

#### Scenario: Enter on a held run rebuilds its screen
- GIVEN the selected run has `holdPoint: "package_review"`
- WHEN the view renders
- THEN the detail shows `En pausa: revisión del package` and the footer contains `Enter reanudar`
- AND WHEN the user presses `Enter`
- THEN the package review of that run is shown

#### Scenario: Keys are ignored while a resume is checked
- GIVEN a resume whose checks are in flight
- WHEN the user presses `esc`
- THEN the history stays as it is

## REMOVED Requirements

None.
